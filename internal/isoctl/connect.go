package isoctl

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// connect opens psql with a credential of its own, which ends with it, and at the latest after the
// hours asked for.
func (p Program) connect(ctx context.Context, args []string) error {
	const usage = "isoctl connect <project> <database> [--access read-only|read-write|owner] [--hours 1] [-- arguments of psql]"
	var more []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, more = args[:i], args[i+1:]
	}
	flags := flag.NewFlagSet("connect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	access, hours := flags.String("access", "read-only", ""), flags.Int("hours", 1, "")
	names, err := parse(flags, args)
	if errors.Is(err, flag.ErrHelp) {
		_, _ = fmt.Fprintln(p.Out, usage)
		return err
	}
	if err != nil {
		return wrong("%w; it is: %s", err, usage)
	}
	if len(names) != 2 {
		return wrong("connect needs a project and a database: %s", usage)
	}
	project, database := names[0], names[1]
	at := "/api/v1/projects/" + url.PathEscape(project) + "/databases/" + url.PathEscape(database)
	answer, err := p.call(ctx, http.MethodGet, at, nil)
	if err != nil {
		return err
	}
	var db struct {
		Endpoints struct{ External string }
	}
	if err := json.Unmarshal(answer, &db); err != nil {
		return err
	}
	if db.Endpoints.External == "" {
		return fmt.Errorf("%s cannot be reached from outside the cluster, so psql cannot either. Somebody who manages it can allow the address you connect from, on its Connect page in the console; that needs an administrator to have set up access from outside. To run SQL without that, use the console's SQL page, or \"isoctl run-sql\"", database)
	}
	answer, err = p.call(ctx, http.MethodPost, at+"/personal-credentials", map[string]any{"access": *access, "hours": *hours})
	if err != nil {
		return err
	}
	var issued struct{ Name, Host, Port, User, Password, URI string }
	if err := json.Unmarshal(answer, &issued); err != nil {
		return err
	}
	defer func() {
		// It ends by itself. This is sooner, and also after an interruption.
		ending, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if _, err := p.call(ending, http.MethodDelete, at+"/credentials/"+url.PathEscape(issued.Name), nil); err != nil {
			_, _ = fmt.Fprintf(p.Err, "isoctl: the credential %s could not be revoked, and ends within %d hours: %v\n", issued.Name, *hours, err)
		}
	}()
	uri, err := url.Parse(issued.URI)
	if err != nil {
		return errors.New("the answer has no address to connect to") // The error would have the password.
	}
	_, _ = fmt.Fprintf(p.Err, "Connecting to %s with %s access. It ends when psql does, and after %s hours at the latest.\n", database, *access, strconv.Itoa(*hours))
	// Not as an argument, which a list of processes shows.
	err = p.Run(ctx, more, []string{"PGHOST=" + issued.Host, "PGPORT=" + issued.Port, "PGUSER=" + issued.User, "PGPASSWORD=" + issued.Password,
		"PGDATABASE=" + uri.Path[min(1, len(uri.Path)):], "PGSSLMODE=" + uri.Query().Get("sslmode"), "PGAPPNAME=isoctl"})
	if errors.Is(err, exec.ErrNotFound) {
		return errors.New("psql is not installed on this machine; it comes with Postgres")
	}
	return err
}
