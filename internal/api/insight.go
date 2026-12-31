package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/prometheus"
)

// Metrics are the series of a database.
type Metrics struct {
	Available bool      `json:"available" doc:"Whether this installation has a Prometheus to ask."`
	Message   string    `json:"message,omitempty" doc:"Why there is nothing, for people."`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Step      int       `json:"stepSeconds" doc:"Seconds between two points."`
	Series    []Series  `json:"series" nullable:"false" doc:"Always the same ones, in the same order. One that nothing is known of has no lines."`
}

// Series is one thing that is measured.
type Series struct {
	Name  string  `json:"name" enum:"cpu,memory,storage,connections,transactions,replication-lag,recoverable-window"`
	Unit  string  `json:"unit" example:"bytes"`
	Limit float64 `json:"limit,omitempty" doc:"What the values cannot go above, for each instance."`
	Lines []Line  `json:"lines" nullable:"false" doc:"One for each instance, or a single one for the whole database."`
}

// Line is a series of one instance.
type Line struct {
	Instance string  `json:"instance,omitempty"`
	Points   []Point `json:"points" nullable:"false"`
}

// Point is a value at a time.
type Point struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

// TopQueries are what a database spent the most on.
type TopQueries struct {
	Since *time.Time `json:"since,omitempty" doc:"When counting began."`
	Items []Query    `json:"items" nullable:"false"`
}

// Query is a statement and what its runs took.
type Query struct {
	ID       string   `json:"id"`
	Text     string   `json:"text" doc:"The statement, with placeholders for its values."`
	Role     string   `json:"role,omitempty" doc:"Who ran it. The role of a credential begins with cred_."`
	Calls    int64    `json:"calls"`
	Rows     int64    `json:"rows" doc:"In all runs together."`
	TotalMS  float64  `json:"totalMilliseconds"`
	MeanMS   float64  `json:"meanMilliseconds"`
	MaxMS    float64  `json:"maxMilliseconds"`
	CacheHit *float64 `json:"cacheHitPercent,omitempty" doc:"How much of what it read was in memory. Left out when it read nothing."`
}

// LogLine is a line that Postgres logged.
type LogLine struct {
	At          time.Time `json:"at"`
	Instance    string    `json:"instance"`
	Severity    string    `json:"severity" example:"ERROR"`
	Message     string    `json:"message"`
	Detail      string    `json:"detail,omitempty"`
	Hint        string    `json:"hint,omitempty"`
	Statement   string    `json:"statement,omitempty" doc:"What was run, when that is logged. Passwords are taken out."`
	Code        string    `json:"code,omitempty" doc:"The SQLSTATE."`
	User        string    `json:"user,omitempty"`
	Application string    `json:"application,omitempty"`
}

// Logs are the latest lines.
type Logs struct {
	Instances []string  `json:"instances" nullable:"false" doc:"Those in these lines."`
	Items     []LogLine `json:"items" nullable:"false" doc:"The oldest first."`
}

const patience = 30 * time.Second

var ranges = map[string]time.Duration{"1h": time.Hour, "6h": 6 * time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour}

func (s *server) insight(api huma.API) {
	add(api, s, "databases", "get-metrics", http.MethodGet, "/projects/{project}/databases/{database}/metrics", "CPU, memory, storage, connections, transactions, replication lag and the recoverable window of a database over time", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Range  string `query:"range" enum:"1h,6h,24h,7d" default:"1h"`
			Points int    `query:"points" minimum:"2" maximum:"500" default:"120" doc:"How many points each line has at most."`
		}) (*body[Metrics], error) {
			db, err := s.database(ctx, in.Project, in.Database, identity.View)
			if err != nil {
				return nil, err
			}
			e, err := s.Engines.For(db)
			if err != nil {
				return nil, err
			}
			var preset v1alpha1.ComputePreset
			if err := s.Client.Get(ctx, client.ObjectKey{Name: db.Spec.Preset}, &preset); client.IgnoreNotFound(err) != nil {
				return nil, err
			}
			return s.measured(ctx, e.Series(db, preset.Spec), ranges[in.Range], in.Points)
		})
	add(api, s, "databases", "list-top-queries", http.MethodGet, "/projects/{project}/databases/{database}/top-queries", "The statements a database spent the most on", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Order string `query:"order" enum:"total-time,mean-time,calls,rows" default:"total-time"`
			Limit int    `query:"limit" minimum:"1" maximum:"100" default:"20"`
		}) (*body[TopQueries], error) {
			db, e, err := s.running(ctx, in.OnDatabase)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			top, err := e.TopQueries(ctx, s.Client, db, engine.QueryOrder(in.Order), in.Limit)
			if err != nil {
				s.log.WarnContext(ctx, "the top queries could not be read", "project", in.Project, "database", in.Database, "error", err)
				return nil, refuse(http.StatusServiceUnavailable, "the database %q does not answer now; try again in a moment", in.Database)
			}
			out := TopQueries{Since: top.Since, Items: make([]Query, 0, len(top.Queries))}
			for _, q := range top.Queries {
				shown := Query{ID: q.ID, Text: q.Text, Role: q.Role, Calls: q.Calls, Rows: q.Rows, TotalMS: milliseconds(q.Total), MeanMS: milliseconds(q.Mean), MaxMS: milliseconds(q.Max)}
				if read := q.BlocksHit + q.BlocksRead; read > 0 {
					hit := 100 * float64(q.BlocksHit) / float64(read)
					shown.CacheHit = &hit
				}
				out.Items = append(out.Items, shown)
			}
			return &body[TopQueries]{out}, nil
		})
	add(api, s, "databases", "list-logs", http.MethodGet, "/projects/{project}/databases/{database}/logs", "What a database logged recently. Older lines are in the cluster's log system, if it has one", http.StatusOK,
		func(ctx context.Context, in *struct {
			OnDatabase
			Instance string    `query:"instance" doc:"Only this server, such as orders-1."`
			Severity string    `query:"severity" enum:"all,warning,error" default:"all" doc:"The least serious lines to have."`
			Since    time.Time `query:"since" doc:"Only later lines."`
			Limit    int       `query:"limit" minimum:"1" maximum:"1000" default:"200"`
		}) (*body[Logs], error) {
			db, e, err := s.running(ctx, in.OnDatabase)
			if err != nil {
				return nil, err
			}
			ctx, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			lines, err := e.Logs(ctx, s.Client, db, engine.LogQuery{Instance: in.Instance, Since: in.Since, Limit: in.Limit, Severity: engine.Severity(in.Severity)})
			if err != nil {
				s.log.WarnContext(ctx, "a log could not be read", "project", in.Project, "database", in.Database, "error", err)
				return nil, refuse(http.StatusServiceUnavailable, "the log of the database %q cannot be read now; try again in a moment", in.Database)
			}
			out := Logs{Instances: []string{}, Items: make([]LogLine, 0, len(lines))}
			for _, l := range lines {
				out.Items = append(out.Items, LogLine{At: l.Time, Instance: l.Instance, Severity: l.Severity, Message: l.Message, Detail: l.Detail, Hint: l.Hint, Statement: l.Statement, Code: l.Code, User: l.User, Application: l.Application})
				if !slices.Contains(out.Instances, l.Instance) {
					out.Instances = append(out.Instances, l.Instance)
				}
			}
			slices.Sort(out.Instances)
			return &body[Logs]{out}, nil
		})
}

func milliseconds(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// running is a database that the caller may see and that has servers to ask.
func (s *server) running(ctx context.Context, in OnDatabase) (*v1alpha1.Database, engine.Engine, error) {
	db, err := s.database(ctx, in.Project, in.Database, identity.View)
	if err != nil {
		return nil, nil, err
	}
	if db.Spec.State == v1alpha1.StateStopped || db.Status.Phase == v1alpha1.PhasePending || db.Status.Version == "" {
		return nil, nil, refuse(http.StatusConflict, "the database %q does not run now; its state is %s", in.Database, cmp.Or(string(db.Status.Phase), "Pending"))
	}
	e, err := s.Engines.For(db)
	return db, e, err
}

// shortest is the least time that a rate is taken over: Prometheus looks every half minute or
// so, and a rate needs a few looks.
const shortest = 2 * time.Minute

// measured asks Prometheus for every series at once.
func (s *server) measured(ctx context.Context, wanted []engine.Series, span time.Duration, points int) (*body[Metrics], error) {
	step := max(span/time.Duration(points-1), 15*time.Second).Round(time.Second)
	to := time.Now().Truncate(step).UTC()
	out := Metrics{Available: s.Prometheus != nil, From: to.Add(-span), To: to, Step: int(step.Seconds()), Series: make([]Series, len(wanted))}
	for i, w := range wanted {
		out.Series[i] = Series{Name: string(w.Name), Unit: w.Unit, Limit: w.Limit, Lines: []Line{}}
	}
	if s.Prometheus == nil {
		out.Message = "This installation is not connected to a Prometheus. A platform administrator can name it in the settings of the Helm chart, under monitoring."
		return &body[Metrics]{out}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	failed := make([]error, len(wanted))
	var all sync.WaitGroup
	for i, w := range wanted {
		all.Go(func() {
			lines, err := s.Prometheus.Range(ctx, w.Query(max(step, shortest)), out.From, out.To, step)
			if err != nil {
				failed[i] = err
				return
			}
			for _, l := range lines {
				out.Series[i].Lines = append(out.Series[i].Lines, Line{Instance: l.Labels["pod"], Points: shown(l.Points)})
			}
			slices.SortFunc(out.Series[i].Lines, func(a, b Line) int { return cmp.Compare(a.Instance, b.Instance) })
			if w.LimitQuery == "" {
				return
			}
			limit, err := s.Prometheus.Now(ctx, w.LimitQuery)
			if failed[i] = err; err == nil && len(limit) > 0 {
				out.Series[i].Limit = limit[0].Points[0].Value
			}
		})
	}
	all.Wait()
	for _, err := range failed {
		if err != nil {
			s.log.WarnContext(ctx, "the metrics could not be read", "error", err)
			return nil, refuse(http.StatusServiceUnavailable, "the cluster's Prometheus does not answer as it should; the database is not affected")
		}
	}
	return &body[Metrics]{out}, nil
}

func shown(points []prometheus.Point) []Point {
	out := make([]Point, len(points))
	for i, p := range points {
		out[i] = Point(p)
	}
	return out
}
