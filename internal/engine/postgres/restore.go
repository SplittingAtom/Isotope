package postgres

import (
	"context"
	"path"
	"strings"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch

const (
	// cleanedAnnotation is on a restored cluster once the credentials of its source are gone.
	cleanedAnnotation = "isotope.splittingatom.io/cleaned"
	// markedAnnotation is the last time that a stopped database can be restored to.
	markedAnnotation = "isotope.splittingatom.io/marked"
	// recoveryTries is how many pods may fail to restore a database before it is given up.
	recoveryTries = 3
)

// inside is the name of the logical database and of its owner. A restored database keeps those
// of its source: only a superuser could change them, and an application goes on with the
// database name it has.
func inside(db *v1alpha1.Database) string { return v1alpha1.Inside(db.Name, &db.Spec) }

// bootstrap makes a new database, or one from the backups of another.
func bootstrap(db *v1alpha1.Database) (*cnpgv1.BootstrapConfiguration, []cnpgv1.ExternalCluster) {
	name, from := inside(db), db.Spec.Origin
	if from == nil {
		// One logical database, and an owner that is an ordinary role: no superuser, and no
		// right to create databases or roles.
		return &cnpgv1.BootstrapConfiguration{InitDB: &cnpgv1.BootstrapInitDB{Database: name, Owner: name, PostInitSQL: replicaSQL(), PostInitApplicationSQL: firstSQL(name)}}, nil
	}
	var target *cnpgv1.RecoveryTarget
	if from.BackupID != "" {
		at := true
		target = &cnpgv1.RecoveryTarget{BackupID: from.BackupID, TargetImmediate: &at}
	} else if from.PointInTime != nil {
		target = &cnpgv1.RecoveryTarget{TargetTime: from.PointInTime.UTC().Format(time.RFC3339)}
	}
	const source = "source"
	return &cnpgv1.BootstrapConfiguration{Recovery: &cnpgv1.BootstrapRecovery{Source: source, Database: name, Owner: name, RecoveryTarget: target}},
		// Every database of a project is in the same folder, so its own description of the store
		// leads to those of its source too.
		[]cnpgv1.ExternalCluster{{Name: source, PluginConfiguration: &cnpgv1.PluginConfiguration{Name: backupPlugin,
			Parameters: map[string]string{"barmanObjectName": db.Name, "serverName": path.Base(from.Path)}}}}
}

// access is who may connect: only with TLS, and in a restored database none of the source's
// credentials, whose passwords came with the data, until they are removed.
func access(db *v1alpha1.Database, running *cnpgv1.Cluster) []string {
	rules := []string{"hostnossl all all all reject"}
	if db.Spec.Origin != nil && !cleaned(running) {
		rules = append(rules, `host all "/^`+rolePrefix+`" all reject`)
	}
	return rules
}

func cleaned(running *cnpgv1.Cluster) bool {
	return running != nil && running.Annotations[cleanedAnnotation] == "true"
}

// clean removes the credentials that came with the data of the source.
func (p postgres) clean(ctx context.Context, c client.Client, db *v1alpha1.Database, running *cnpgv1.Cluster) error {
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	roles, err := credentialRoles(ctx, conn)
	if err != nil {
		return err
	}
	if err := p.lower(ctx, c, conn, db, roles...); err != nil {
		return err
	}
	if err := clean(ctx, conn, inside(db), roles); err != nil {
		return err
	}
	before := running.DeepCopy()
	metav1.SetMetaDataAnnotation(&running.ObjectMeta, cleanedAnnotation, "true")
	return c.Patch(ctx, running, client.MergeFrom(before))
}

func credentialRoles(ctx context.Context, conn *pgx.Conn) ([]string, error) {
	rows, err := conn.Query(ctx, "SELECT rolname FROM pg_roles WHERE starts_with(rolname, $1)", rolePrefix)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func clean(ctx context.Context, conn *pgx.Conn, database string, roles []string) error {
	for _, role := range roles {
		if err := revoke(ctx, conn, database, role); err != nil {
			return err
		}
	}
	return nil
}

// Mark commits something that changes nothing, and returns a time before that. A restore can
// stop only at a commit after the time it is asked for, and a quiet database may have none.
func (p postgres) Mark(ctx context.Context, c client.Client, db *v1alpha1.Database, archived bool) (time.Time, error) {
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return mark(ctx, conn, archived)
}

func mark(ctx context.Context, conn *pgx.Conn, archived bool) (time.Time, error) {
	var at time.Time
	if err := conn.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&at); err != nil {
		return at, err
	}
	// A message by itself is no change that has a commit. A transaction with a number has one.
	if _, err := conn.Exec(ctx, "SELECT pg_current_xact_id()"); err != nil {
		return at, err
	}
	if archived {
		return at, archiveNow(ctx, conn)
	}
	return at, nil
}

// marked is the time a stopped database was marked at, or nil.
func marked(cluster *cnpgv1.Cluster) *metav1.Time {
	at, err := time.Parse(time.RFC3339, cluster.Annotations[markedAnnotation])
	if err != nil || cluster.Annotations[hibernationAnnotation] != "on" {
		return nil
	}
	return &metav1.Time{Time: at}
}

// unrestorable says that the operator's attempts to restore a database failed.
func unrestorable(ctx context.Context, c client.Client, db *v1alpha1.Database) (bool, error) {
	var jobs batchv1.JobList
	if err := c.List(ctx, &jobs, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name}); err != nil {
		return false, err
	}
	for _, job := range jobs.Items {
		if strings.Contains(job.Name, "recovery") && job.Status.Failed >= recoveryTries {
			return true, nil
		}
	}
	return false, nil
}
