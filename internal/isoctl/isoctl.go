package isoctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"sigs.k8s.io/yaml"
)

const intro = `isoctl does from a terminal what Isotope's console does.

  isoctl <command> [names...] [--field value...] [-o json]
  isoctl <command> --help
  isoctl connect <project> <database> [--access read-only] [--hours 1] [-- arguments of psql]

ISOTOPE_URL is the address of Isotope, such as https://isotope.example.com.
ISOTOPE_TOKEN is an access token from the console, or your personal key of Catalyst. "connect"
needs the key, because only a person is given a password. It can be in a file that
ISOTOPE_TOKEN_FILE names instead.

Commands:
`

// Program is one run of isoctl.
type Program struct {
	In          io.Reader
	Out, Err    io.Writer
	Environment func(string) string
	// Run starts psql. Tests have their own.
	Run func(ctx context.Context, arguments, environment []string) error
}

// errUsage is a mistake in how isoctl was called.
var errUsage = errors.New("")

func wrong(format string, a ...any) error {
	return fmt.Errorf("%w"+format, append([]any{errUsage}, a...)...)
}

// Main does what the arguments say and returns the exit code: 2 when they are wrong, 1 when it
// did not work.
func (p Program) Main(ctx context.Context, args []string) int {
	err := p.main(ctx, args)
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if psql := (*exec.ExitError)(nil); errors.As(err, &psql) && psql.ExitCode() > 0 {
		return psql.ExitCode() // It has said what was wrong.
	}
	_, _ = fmt.Fprintln(p.Err, "isoctl: "+err.Error())
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

func (p Program) main(ctx context.Context, args []string) error {
	all, err := commands()
	if err != nil {
		return err
	}
	if len(args) == 0 || slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		_, _ = fmt.Fprint(p.Out, intro)
		table := tabwriter.NewWriter(p.Out, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(table, "  connect\tOpen psql on a database that can be reached from outside the cluster")
		for _, c := range all {
			about, _, _ := strings.Cut(c.about, ". ") // Its help has the rest.
			_, _ = fmt.Fprintf(table, "  %s\t%s\n", c.name, about)
		}
		return table.Flush()
	}
	if args[0] == "connect" {
		return p.connect(ctx, args[1:])
	}
	i := slices.IndexFunc(all, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		return wrong("there is no command %q; \"isoctl help\" lists them", args[0])
	}
	return p.operate(ctx, all[i], args[1:])
}

// given is the value of a flag, once it is there.
type given struct {
	field  field
	values []string
}

func (g *given) String() string   { return "" }
func (g *given) IsBoolFlag() bool { return g.field.kind == "boolean" }
func (g *given) Set(s string) error {
	if g.field.many {
		g.values = append(g.values, s)
	} else {
		g.values = []string{s}
	}
	return nil
}

// value is what goes into the body.
func (g *given) value() (any, error) {
	if g.field.many {
		return slices.DeleteFunc(slices.Clone(g.values), func(s string) bool { return s == "" }), nil
	}
	switch s := g.values[0]; g.field.kind {
	case "integer", "number":
		if _, err := strconv.ParseFloat(s, 64); err != nil {
			return nil, wrong("--%s needs a number, and is %q", g.field.name, s)
		}
		return json.Number(s), nil
	case "boolean":
		on, err := strconv.ParseBool(s)
		if err != nil {
			return nil, wrong("--%s needs true or false, and is %q", g.field.name, s)
		}
		return on, nil
	case "json":
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return nil, wrong("--%s needs JSON: %w", g.field.name, err)
		}
		return v, nil
	default:
		return s, nil
	}
}

func (p Program) operate(ctx context.Context, c command, args []string) error {
	flags := flag.NewFlagSet(c.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	output, from := flags.String("o", "text", ""), ""
	if c.body {
		flags.StringVar(&from, "from", "", "")
	}
	all := make([]*given, len(c.fields))
	for i, f := range c.fields {
		all[i] = &given{field: f}
		flags.Var(all[i], f.name, "")
	}
	names, err := parse(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		p.help(c)
		return err
	}
	if err != nil {
		return wrong("%w; \"isoctl %s --help\" lists what it takes", err, c.name)
	}
	if len(names) != len(c.arguments) {
		return wrong("%s needs %s, and got %d", c.name, cmp.Or(strings.Join(brackets(c.arguments), " "), "no names"), len(names))
	}
	if *output != "text" && *output != "json" {
		return wrong("-o is text or json, and not %q", *output)
	}
	path := c.path
	for i, name := range names {
		if name == "" {
			return wrong("<%s> is empty", c.arguments[i])
		}
		path = strings.Replace(path, "{"+c.arguments[i]+"}", url.PathEscape(name), 1)
	}
	body, query := map[string]any{}, url.Values{}
	if from != "" {
		if body, err = p.read(from); err != nil {
			return err
		}
	}
	for _, g := range all {
		if g.values == nil {
			continue
		}
		if g.field.query {
			query[g.field.name] = g.values
			continue
		}
		v, err := g.value()
		if err != nil {
			return err
		}
		if err := put(body, g.field.name, v); err != nil {
			return err
		}
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	var sent any
	if c.body {
		sent = body
	}
	answer, err := p.call(ctx, c.method, path, sent)
	if err != nil {
		return err
	}
	return p.show(answer, *output == "json")
}

func brackets(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = "<" + name + ">"
	}
	return out
}

func (p Program) help(c command) {
	_, _ = fmt.Fprintf(p.Out, "%s.\n\n  isoctl %s\n\n", c.about, strings.Join(append([]string{c.name}, brackets(c.arguments)...), " "))
	table := tabwriter.NewWriter(p.Out, 0, 0, 2, ' ', 0)
	for _, f := range c.fields {
		what := cmp.Or(strings.Join(f.options, "|"), f.kind)
		if f.kind == "boolean" {
			what = "=true|=false"
		}
		if f.many {
			what += ", as often as needed"
		}
		_, _ = fmt.Fprintf(table, "  --%s\t%s\t%s\n", f.name, what, f.about)
	}
	if c.body {
		_, _ = fmt.Fprintln(table, "  --from\tfile\tThe whole request in YAML or JSON, \"-\" for the input. Keys and other secrets go this way only.")
	}
	_, _ = fmt.Fprintln(table, "  -o\ttext|json\tHow the answer is written.")
	_ = table.Flush()
}

// parse reads flags before, between and after the names, up to "--".
func parse(flags *flag.FlagSet, args []string) (names []string, err error) {
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		rest := flags.Args()
		if len(rest) == 0 {
			return names, nil
		}
		names, args = append(names, rest[0]), rest[1:]
	}
}

func put(body map[string]any, name string, v any) error {
	parts := strings.Split(name, ".")
	for _, part := range parts[:len(parts)-1] {
		if body[part] == nil {
			body[part] = map[string]any{}
		}
		inner, ok := body[part].(map[string]any)
		if !ok {
			return wrong("--%s does not fit what --from has", name)
		}
		body = inner
	}
	body[parts[len(parts)-1]] = v
	return nil
}

// read is what --from names.
func (p Program) read(from string) (map[string]any, error) {
	var text []byte
	var err error
	if from == "-" {
		text, err = io.ReadAll(p.In)
	} else {
		text, err = os.ReadFile(from) //nolint:gosec // The person who runs isoctl names it.
	}
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if err := yaml.Unmarshal(text, &body); err != nil {
		return nil, errors.New("--from is not YAML or JSON of an object") // The error could repeat a key.
	}
	return body, nil
}

func (p Program) call(ctx context.Context, method, path string, body any) ([]byte, error) {
	address, token := p.Environment("ISOTOPE_URL"), p.Environment("ISOTOPE_TOKEN")
	if file := p.Environment("ISOTOPE_TOKEN_FILE"); token == "" && file != "" {
		text, err := os.ReadFile(file) //nolint:gosec // As above.
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(text))
	}
	if address == "" || token == "" {
		return nil, wrong("ISOTOPE_URL and ISOTOPE_TOKEN are needed; \"isoctl help\" says what they are")
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return nil, wrong("ISOTOPE_URL has to be like https://isotope.example.com")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost" && !ip.IsLoopback()) {
		return nil, wrong("ISOTOPE_URL has to begin with https://, because the token goes there")
	}
	var text io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		text = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(address, "/")+path, text)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	// A token must not follow a redirect to somewhere else.
	caller := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := caller.Do(request) //nolint:gosec // The person who runs isoctl gives the address.
	if err != nil {
		return nil, fmt.Errorf("Isotope does not answer: %w", err) //nolint:staticcheck // It begins with a name.
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode/100 == 2 {
		return answer, nil
	}
	var refused struct {
		Error struct{ Message string }
	}
	if json.Unmarshal(answer, &refused) != nil || refused.Error.Message == "" {
		return nil, fmt.Errorf("the answer is %s and not one of Isotope's; is ISOTOPE_URL its address?", response.Status)
	}
	return nil, errors.New(refused.Error.Message)
}

func (p Program) show(answer []byte, asJSON bool) error {
	if len(bytes.TrimSpace(answer)) == 0 {
		return nil
	}
	if asJSON {
		var out bytes.Buffer
		if err := json.Indent(&out, answer, "", "  "); err != nil {
			return err
		}
		_, err := fmt.Fprintln(p.Out, strings.TrimSpace(out.String()))
		return err
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if json.Unmarshal(answer, &list) == nil && list.Items != nil {
		return p.table(list.Items)
	}
	text, err := yaml.JSONToYAML(answer)
	if err != nil {
		return err
	}
	_, err = p.Out.Write(text)
	return err
}

// table has a row for each and a column for everything simple about them, with the name first.
func (p Program) table(items []map[string]any) error {
	var columns []string
	for _, item := range items {
		if status, ok := item["status"].(map[string]any); ok {
			item["status"] = status["phase"]
		}
		for name, v := range item {
			switch v.(type) {
			case map[string]any, []any, nil:
			default:
				if !slices.Contains(columns, name) {
					columns = append(columns, name)
				}
			}
		}
	}
	slices.SortFunc(columns, func(a, b string) int {
		if a == "name" || b == "name" {
			return cmp.Compare(strings.Count(b, "name"), strings.Count(a, "name"))
		}
		return strings.Compare(a, b)
	})
	if len(items) == 0 {
		_, err := fmt.Fprintln(p.Out, "There are none.")
		return err
	}
	table := tabwriter.NewWriter(p.Out, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(table, strings.ToUpper(strings.Join(columns, "\t")))
	for _, item := range items {
		row := make([]string, len(columns))
		for i, name := range columns {
			switch v := item[name].(type) {
			case nil:
				row[i] = "-"
			case float64:
				row[i] = strconv.FormatFloat(v, 'f', -1, 64)
			default:
				row[i] = strings.Join(strings.Fields(fmt.Sprint(v)), " ")
			}
		}
		_, _ = fmt.Fprintln(table, strings.Join(row, "\t"))
	}
	return table.Flush()
}
