package postgres

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/jackc/pgx/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/engine"
)

const (
	port = "5432"
	// manager is the role Isotope logs in as. The operator looks after it, and takes away every
	// membership that is not on its list whenever it applies that. So it has just one, in keeper.
	manager = "isotope"
	// keeper is the role Isotope manages the others with, and that the rights over them belong to.
	// It is no superuser: it can make roles, give them what the owner of the database has, and end
	// their sessions.
	keeper = "isotope_admin"
	// readers and writers have the rights of the two lower access levels.
	readers = "isotope_read"
	writers = "isotope_write"
	// rolePrefix tells the roles of credentials from all others.
	rolePrefix = "cred_"

	// behind is how long to wait for a replica to hear of a change.
	behind = 5 * time.Second

	iterations = 4096 // As Postgres itself does. The password is random, so more adds nothing.
)

func identifier(name string) string { return pgx.Identifier{name}.Sanitize() }

func literal(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// managerName is that of the operator's role resource and of the Secret with the password.
func managerName(db *v1alpha1.Database) string { return db.Name + "-isotope" }

// quiet are the settings that could put a statement of Isotope's in a log, and the value with
// which they do not. A verifier has no place there.
var quiet = [][2]string{
	{"log_statement", "none"}, {"log_min_duration_statement", "-1"}, {"log_min_duration_sample", "-1"}, {"log_transaction_sample_rate", "0"},
	{"log_min_error_statement", "panic"},
}

// silent is for the statements of people. An error can quote a piece of one, and a password with
// it. Isotope keeps a record of its own of what they run.
var silent = append(slices.Clone(quiet), [2]string{"log_min_messages", "fatal"})

// replicaSQL makes the role that standbys connect with, once, in the database postgres.
//
// The operator makes it too, when the first server starts, and tries only once. In the same moment
// another part of it takes CONNECT on that database away from PUBLIC. When the two meet, Postgres
// refuses one of them with "tuple concurrently updated", and without the role no standby ever
// starts. The operator leaves the role alone when it is there with these rights.
func replicaSQL() []string {
	const role = cnpgv1.StreamingReplicationUser
	return []string{
		"CREATE ROLE " + role + " LOGIN REPLICATION",
		"GRANT CONNECT ON DATABASE postgres TO " + role,
		"GRANT EXECUTE ON FUNCTION pg_catalog.pg_ls_dir(text, boolean, boolean), pg_catalog.pg_stat_file(text, boolean), " +
			"pg_catalog.pg_read_binary_file(text), pg_catalog.pg_read_binary_file(text, bigint, bigint, boolean) TO " + role,
	}
}

// firstSQL runs once as the superuser, when the database is made. Nothing needs one afterwards.
func firstSQL(owner string) []string {
	statements := []string{
		"CREATE ROLE " + keeper + " NOLOGIN CREATEROLE",
		"GRANT " + identifier(owner) + " TO " + keeper + " WITH ADMIN TRUE, INHERIT TRUE, SET TRUE",
		"GRANT pg_signal_backend, pg_monitor TO " + keeper,
		"GRANT EXECUTE ON FUNCTION pg_switch_wal() TO " + keeper,
		"CREATE ROLE " + manager + " NOLOGIN",
		"GRANT " + keeper + " TO " + manager,
	}
	for _, setting := range silent {
		statements = append(statements, "GRANT SET ON PARAMETER "+setting[0]+" TO "+keeper)
	}
	return statements
}

// manage has the operator let Isotope's role log in, with a password only the Secret has.
func (postgres) manage(ctx context.Context, c client.Client, db *v1alpha1.Database) error {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: managerName(db), Namespace: db.Namespace}}
	switch err := c.Get(ctx, client.ObjectKeyFromObject(secret), secret); {
	case apierrors.IsNotFound(err):
		secret.Labels = map[string]string{"cnpg.io/reload": "true", "app.kubernetes.io/managed-by": "isotope"}
		secret.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(db, v1alpha1.GroupVersion.WithKind("Database"))}
		secret.Type = corev1.SecretTypeBasicAuth
		secret.Data = map[string][]byte{corev1.BasicAuthUsernameKey: []byte(manager), corev1.BasicAuthPasswordKey: []byte(rand.Text())}
		if err := c.Create(ctx, secret); err != nil {
			return err
		}
	case err != nil:
		return err
	}
	return own(ctx, c, db, db.Name, &cnpgv1.DatabaseRole{ObjectMeta: metav1.ObjectMeta{Name: managerName(db), Namespace: db.Namespace}, Spec: cnpgv1.DatabaseRoleSpec{
		ClusterRef: corev1.LocalObjectReference{Name: db.Name}, ReclaimPolicy: cnpgv1.DatabaseRoleReclaimRetain,
		RoleConfiguration: cnpgv1.RoleConfiguration{Name: manager, Login: true, ConnectionLimit: -1,
			InRoles: []string{keeper}, PasswordSecret: &cnpgv1.LocalObjectReference{Name: managerName(db)}},
	}})
}

// connect logs in as Isotope's role. Without an address it is the primary.
func (p postgres) connect(ctx context.Context, c client.Client, db *v1alpha1.Database, address string) (*pgx.Conn, error) {
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: managerName(db)}, &secret); err != nil {
		return nil, err
	}
	return p.enter(ctx, c, db, manager, string(secret.Data[corev1.BasicAuthPasswordKey]), func(config *pgx.ConnConfig) {
		config.Host = cmp.Or(address, config.Host)
		config.RuntimeParams = map[string]string{"application_name": "isotope", "role": keeper, "search_path": "pg_catalog", "statement_timeout": "60s", "lock_timeout": "10s"}
	})
}

// enter logs in as any role, over TLS and only to a server of this database.
func (p postgres) enter(ctx context.Context, c client.Client, db *v1alpha1.Database, user, password string, configure func(*pgx.ConnConfig)) (*pgx.Conn, error) {
	certificate, err := p.Certificate(ctx, c, db)
	if err != nil {
		return nil, err
	}
	authorities := x509.NewCertPool()
	if !authorities.AppendCertsFromPEM(certificate) {
		return nil, fmt.Errorf("the certificate of the database %q cannot be read", db.Name)
	}
	config, err := pgx.ParseConfig("sslmode=disable")
	if err != nil {
		return nil, err
	}
	config.Host, config.Port, config.Database, config.User, config.Password = endpoints(db).Direct, 5432, inside(db), user, password
	config.TLSConfig = &tls.Config{RootCAs: authorities, ServerName: endpoints(db).Direct, MinVersion: tls.VersionTLS12}
	config.ConnectTimeout = 10 * time.Second
	if p.dial != nil {
		config.DialFunc = p.dial
		config.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	}
	configure(config)
	return pgx.ConnectConfig(ctx, config)
}

// Certificate is the authority that signed the certificates of the database's endpoints.
func (postgres) Certificate(ctx context.Context, c client.Client, db *v1alpha1.Database) ([]byte, error) {
	var secret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: db.Namespace, Name: db.Name + "-ca"}, &secret); err != nil {
		return nil, err
	}
	return secret.Data["ca.crt"], nil
}

// Role is the name a credential has in the database.
func (postgres) Role(credential string) string { return rolePrefix + credential }

// Connection is how to reach the primary through the pooler.
func (postgres) Connection(db *v1alpha1.Database, role, password string) engine.Connection {
	at := endpoints(db)
	address := func(host, port string) string { return uri(host, port, inside(db), role, password) }
	c := engine.Connection{Host: at.Pooled, Port: port, Database: inside(db), User: role, Password: password, URI: address(at.Pooled, port)}
	// The replica that makes a database highly available is not what this is for (R-CONN-4).
	if db.Spec.ReadReplicas > 0 {
		c.ReadOnlyHost, c.ReadOnlyURI = at.ReadOnly, address(at.ReadOnly, port)
	}
	if s := db.Status.Endpoints; s != nil && s.External != "" && db.Spec.Exposure.External {
		if host, port, err := net.SplitHostPort(s.External); err == nil {
			c.ExternalHost, c.ExternalPort, c.ExternalURI = host, port, address(host, port)
		}
	}
	return c
}

// Verifier is what Postgres keeps instead of a password: it can check one, and is none.
func (postgres) Verifier(password string) (string, error) {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt) // It never fails.
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	sign := func(text string) []byte {
		h := hmac.New(sha256.New, salted)
		h.Write([]byte(text))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(sign("Client Key"))
	encode := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, encode(salt), encode(stored[:]), encode(sign("Server Key"))), nil
}

var verifier = regexp.MustCompile(`^SCRAM-SHA-256\$[0-9]+:[A-Za-z0-9+/=]+\$[A-Za-z0-9+/=]+:[A-Za-z0-9+/=]+$`)

// rights gives the two groups what they are to have on everything the owner has made, and will
// make. What an extension made is not the owner's, and has its own rules.
const rights = `
DO $do$
DECLARE o record;
BEGIN
  FOR o IN SELECT nspname FROM pg_namespace WHERE pg_has_role(current_user, nspowner, 'USAGE') AND nspname !~ '^pg_' AND nspname <> 'information_schema' LOOP
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO isotope_read, isotope_write', o.nspname);
  END LOOP;
  FOR o IN SELECT n.nspname, c.relname, c.relkind FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
      WHERE c.relowner = current_user::regrole AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S') AND n.nspname !~ '^pg_' LOOP
    IF o.relkind = 'S' THEN
      EXECUTE format('GRANT SELECT ON SEQUENCE %I.%I TO isotope_read', o.nspname, o.relname);
      EXECUTE format('GRANT USAGE, SELECT, UPDATE ON SEQUENCE %I.%I TO isotope_write', o.nspname, o.relname);
    ELSE
      EXECUTE format('GRANT SELECT ON TABLE %I.%I TO isotope_read', o.nspname, o.relname);
      EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE %I.%I TO isotope_write', o.nspname, o.relname);
    END IF;
  END LOOP;
  ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO isotope_read, isotope_write;
  ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO isotope_read;
  ALTER DEFAULT PRIVILEGES GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO isotope_write;
  ALTER DEFAULT PRIVILEGES GRANT SELECT ON SEQUENCES TO isotope_read;
  ALTER DEFAULT PRIVILEGES GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO isotope_write;
END $do$`

// Grant makes the role of a credential what it has to be, as often as it is asked.
func (p postgres) Grant(ctx context.Context, c client.Client, db *v1alpha1.Database, login engine.Login) error {
	if !verifier.MatchString(login.Verifier) || !strings.HasPrefix(login.Role, rolePrefix) {
		return errors.New("this is not a login for a credential")
	}
	if db.Spec.Origin != nil {
		var running cnpgv1.Cluster
		if err := c.Get(ctx, client.ObjectKeyFromObject(db), &running); err != nil {
			return err
		}
		if !cleaned(&running) {
			return errors.New("the credentials that came with the restored data are not removed yet")
		}
	}
	if login.Access == v1alpha1.AccessSuperuser {
		return p.raise(ctx, c, db, login)
	}
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return grant(ctx, conn, inside(db), login, true)
}

// grant makes a role. With everything, the groups get their rights on all that the owner has made so
// far. Without, it is for a guest, and only if they never did: what is made afterwards has them from
// the start.
func grant(ctx context.Context, conn *pgx.Conn, database string, login engine.Login, everything bool) error {
	guest := !everything
	role, owner, until := identifier(login.Role), identifier(database), "infinity"
	if login.ValidUntil != nil {
		until = login.ValidUntil.UTC().Format(time.RFC3339)
	}
	for _, setting := range quiet {
		if _, err := conn.Exec(ctx, "SET "+setting[0]+" TO "+literal(setting[1])); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// One at a time, also when two controllers run for a moment.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('isotope'))"); err != nil {
			return err
		}
		for _, name := range []string{readers, writers, login.Role} {
			var there bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1)", name).Scan(&there); err != nil {
				return err
			}
			if !there {
				if _, err := tx.Exec(ctx, "CREATE ROLE "+identifier(name)); err != nil {
					return err
				}
			}
		}
		if !everything {
			if err := tx.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM pg_default_acl WHERE defaclrole = to_regrole($1) AND defaclobjtype = 'r' AND defaclacl::text LIKE '%"+readers+"=%')", owner).Scan(&everything); err != nil {
				return err
			}
		}
		var statements []string
		if everything {
			// A new database lets in nobody but its owner.
			statements = append(statements, "SET LOCAL ROLE "+owner, "GRANT CONNECT, TEMPORARY ON DATABASE "+owner+" TO "+readers+", "+writers, rights, "RESET ROLE")
		}
		statements = append(statements, "ALTER ROLE "+role+" LOGIN PASSWORD "+literal(login.Verifier)+" VALID UNTIL "+literal(until))
		if guest {
			for _, setting := range silent {
				statements = append(statements, "ALTER ROLE "+role+" SET "+setting[0]+" TO "+literal(setting[1]))
			}
		}
		switch login.Access {
		case v1alpha1.AccessReadOnly:
			statements = append(statements, "GRANT "+readers+" TO "+role)
		case v1alpha1.AccessReadWrite:
			statements = append(statements, "GRANT "+writers+" TO "+role)
		case v1alpha1.AccessOwner:
			// It acts as the owner from the start, so what it makes is the owner's and stays when the
			// credential goes.
			statements = append(statements, "GRANT "+owner+" TO "+role, "ALTER ROLE "+role+" SET role TO "+literal(database))
		case v1alpha1.AccessSuperuser:
			// The rest of its rights come from the operator. It acts as itself, because acting as the
			// owner would take them away.
			statements = append(statements, "GRANT "+owner+" TO "+role)
		default:
			return fmt.Errorf("there is no access %q", login.Access)
		}
		for _, statement := range statements {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	})
}

// Revoke ends the sessions of a role and removes it. What it owns goes to the owner.
func (p postgres) Revoke(ctx context.Context, c client.Client, db *v1alpha1.Database, role string) error {
	if !strings.HasPrefix(role, rolePrefix) {
		return errors.New("this is not the role of a credential")
	}
	conn, err := p.open(ctx, c, db, "")
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	if err := p.lower(ctx, c, conn, db, role); err != nil {
		return err
	}
	if err := revoke(ctx, conn, inside(db), role); err != nil {
		return err
	}
	// A session on a replica lasts too, and one of an owner keeps its rights without its role.
	var pods corev1.PodList
	if err := c.List(ctx, &pods, client.InNamespace(db.Namespace), client.MatchingLabels{"cnpg.io/cluster": db.Name, "cnpg.io/podRole": "instance"}); err != nil {
		return err
	}
	for _, pod := range pods.Items {
		if pod.Status.PodIP == "" || pod.Status.Phase != corev1.PodRunning {
			continue // Nobody is connected to it.
		}
		if err := p.dismiss(ctx, c, db, pod.Status.PodIP, role); err != nil {
			return fmt.Errorf("the sessions on %s: %w", pod.Name, err)
		}
	}
	return nil
}

// dismiss waits until a server knows that a role is gone, and ends the sessions that are left of
// roles that are no more.
func (p postgres) dismiss(ctx context.Context, c client.Client, db *v1alpha1.Database, address, role string) error {
	conn, err := p.open(ctx, c, db, address)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	return dismiss(ctx, conn, role)
}

func archiveNow(ctx context.Context, conn *pgx.Conn) error {
	var last string
	if err := conn.QueryRow(ctx, "SELECT pg_walfile_name(pg_switch_wal())").Scan(&last); err != nil {
		return err
	}
	for deadline := time.Now().Add(30 * time.Second); ; {
		var archived bool
		if err := conn.QueryRow(ctx, "SELECT coalesce(last_archived_wal >= $1, false) FROM pg_stat_archiver", last).Scan(&archived); err != nil || archived {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("the log does not reach the object store")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func dismiss(ctx context.Context, conn *pgx.Conn, role string) error {
	for deadline := time.Now().Add(behind); ; {
		var there bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1)", role).Scan(&there); err != nil {
			return err
		}
		if !there {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("it is behind the primary, and still has the role")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	_, err := conn.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE usesysid <> 0 AND usesysid NOT IN (SELECT oid FROM pg_roles)")
	return err
}

func revoke(ctx context.Context, conn *pgx.Conn, database, role string) error {
	var there bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1)", role).Scan(&there); err != nil || !there {
		return err
	}
	name := identifier(role)
	// First nobody new gets in, which has to be committed before the others are sent away.
	if _, err := conn.Exec(ctx, "ALTER ROLE "+name+" NOLOGIN PASSWORD NULL"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE usename = $1", role); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		for _, statement := range []string{
			"GRANT " + name + " TO " + keeper + " WITH INHERIT TRUE, SET TRUE",
			"REASSIGN OWNED BY " + name + " TO " + identifier(database),
			"DROP OWNED BY " + name,
			"DROP ROLE " + name,
		} {
			if _, err := tx.Exec(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	})
}
