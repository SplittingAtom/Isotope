package mcp

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"time"
)

type nothing struct{}

type inProject struct {
	Project string `json:"project" jsonschema:"name of the project"`
}

type onDatabase struct {
	Project  string `json:"project" jsonschema:"name of the project"`
	Database string `json:"database" jsonschema:"name of the database"`
}

func (d onDatabase) path(more ...string) string {
	return to(append([]string{"projects", d.Project, "databases", d.Database}, more...)...)
}

type window struct {
	Day      string `json:"day" jsonschema:"day of the week, such as sunday"`
	StartUTC string `json:"startUTC" jsonschema:"time of day it begins, in UTC, such as 02:00"`
}

type exposure struct {
	External         bool     `json:"external" jsonschema:"whether the database can be reached from outside the cluster"`
	AllowedAddresses []string `json:"allowedAddresses,omitempty" jsonschema:"address ranges that may connect, such as 203.0.113.7/32; needed when external is true"`
}

type create struct {
	inProject
	Name               string            `json:"name" jsonschema:"name of the new database: lowercase letters, digits and dashes"`
	Version            string            `json:"version" jsonschema:"major version of Postgres, such as 18; see list_catalog"`
	Preset             string            `json:"preset" jsonschema:"compute size, such as small; see list_catalog"`
	Storage            string            `json:"storage" jsonschema:"storage of each instance, such as 10Gi; it can grow later and never shrink"`
	Flavor             string            `json:"flavor,omitempty" jsonschema:"standard, or vector for embeddings; left out, standard"`
	Shape              string            `json:"shape,omitempty" jsonschema:"single, or highly-available for a standby that takes over; left out, single"`
	ReadReplicas       int32             `json:"readReplicas,omitempty" jsonschema:"copies for reading, 0 to 5"`
	StorageGrowthLimit string            `json:"storageGrowthLimit,omitempty" jsonschema:"turns on automatic growth of the storage, up to this size"`
	Extensions         []string          `json:"extensions,omitempty" jsonschema:"extensions to enable; see list_catalog"`
	Parameters         map[string]string `json:"parameters,omitempty" jsonschema:"settings of Postgres that differ from the default; see list_catalog"`
	RetentionDays      *int32            `json:"retentionDays,omitempty" jsonschema:"how many days back it can be restored to; left out, 7"`
	DeletionProtection *bool             `json:"deletionProtection,omitempty" jsonschema:"refuses to delete it while true; left out, true for highly-available and false for single"`
	MaintenanceWindow  *window           `json:"maintenanceWindow,omitempty" jsonschema:"when minor upgrades may restart it; left out, the project's"`
	Exposure           *exposure         `json:"exposure,omitempty" jsonschema:"access from outside the cluster; left out, none"`
}

type update struct {
	onDatabase
	Shape              *string   `json:"shape,omitempty" jsonschema:"single or highly-available"`
	ReadReplicas       *int32    `json:"readReplicas,omitempty" jsonschema:"copies for reading, 0 to 5"`
	Storage            *string   `json:"storage,omitempty" jsonschema:"storage of each instance, such as 20Gi; it can only grow"`
	StorageGrowthLimit *string   `json:"storageGrowthLimit,omitempty" jsonschema:"how far the storage may grow by itself; an empty text turns that off"`
	RetentionDays      *int32    `json:"retentionDays,omitempty" jsonschema:"how many days back it can be restored to"`
	MaintenanceWindow  *window   `json:"maintenanceWindow,omitempty" jsonschema:"when minor upgrades may restart it"`
	DeletionProtection *bool     `json:"deletionProtection,omitempty" jsonschema:"refuses to delete the database while true"`
	Exposure           *exposure `json:"exposure,omitempty" jsonschema:"access from outside the cluster"`
	SQLWriters         *[]string `json:"sqlWriters,omitempty" jsonschema:"email addresses of the members who may change data with run_sql_write without managing the database; the list replaces the present one"`
}

func (u update) body() object {
	return without(object{"shape": u.Shape, "readReplicas": u.ReadReplicas, "storage": u.Storage, "storageGrowthLimit": u.StorageGrowthLimit, "backup": retention(u.RetentionDays),
		"maintenanceWindow": u.MaintenanceWindow, "deletionProtection": u.DeletionProtection, "exposure": u.Exposure, "sqlWriters": u.SQLWriters})
}

type onCredential struct {
	onDatabase
	Credential string `json:"credential" jsonschema:"name of the credential"`
}

type issue struct {
	onDatabase
	Name       string `json:"name" jsonschema:"name of the credential, such as orders-app"`
	Access     string `json:"access" jsonschema:"read-only, read-write, or owner to change the schema too"`
	Namespace  string `json:"namespace" jsonschema:"Kubernetes namespace of the application, one that list_namespaces returns"`
	SecretName string `json:"secretName,omitempty" jsonschema:"name of the Secret to write; left out, the credential's name"`
}

type onBackup struct {
	inProject
	Backup string `json:"backup" jsonschema:"name of the backup"`
}

type newBackup struct {
	onDatabase
	Name string `json:"name" jsonschema:"name of the backup, such as before-launch"`
}

type clone struct {
	onDatabase
	Name    string `json:"name" jsonschema:"name of the new database"`
	Preset  string `json:"preset,omitempty" jsonschema:"compute size; left out, that of the source"`
	Shape   string `json:"shape,omitempty" jsonschema:"single or highly-available; left out, that of the source"`
	Storage string `json:"storage,omitempty" jsonschema:"storage of each instance; left out, that of the source, and never less"`
}

type majorUpgrade struct {
	onDatabase
	Version string `json:"version" jsonschema:"the major version to upgrade to, such as 19; list_catalog has those on offer"`
}

type restore struct {
	clone
	PointInTime string `json:"pointInTime,omitempty" jsonschema:"time to go back to, with its zone, such as 2027-01-31T09:30:00Z; give this or a backup"`
	Backup      string `json:"backup,omitempty" jsonschema:"name of a backup of the database; give this or a pointInTime"`
}

type onOperation struct {
	inProject
	Operation string `json:"operation" jsonschema:"name of the operation, as another tool gave it"`
}

type listOperations struct {
	inProject
	Database string `json:"database,omitempty" jsonschema:"only those of this database"`
	Limit    int    `json:"limit,omitempty" jsonschema:"how many to return, up to 200; left out, 50"`
	Before   string `json:"before,omitempty" jsonschema:"to read on: next of the previous answer"`
}

type runs struct {
	onDatabase
	Statement string `json:"statement" jsonschema:"one statement of SQL"`
	MaxRows   int    `json:"maxRows,omitempty" jsonschema:"how many rows to return at most; left out, as many as the installation allows"`
}

func (c *call) run(ctx context.Context, in runs, allowChanges bool) (any, error) {
	body := object{"statement": in.Statement, "allowChanges": allowChanges}
	if in.MaxRows != 0 {
		body["maxRows"] = in.MaxRows
	}
	return c.send(ctx, http.MethodPost, in.path("sql"), body)
}

const follow = " Answers at once with an operation to follow with get_operation."

// tools are all there are.
//
//nolint:gochecknoglobals // It is a table.
var tools = []tool{
	define("list_projects", reads, "The projects you have a role in, with the quota of each and what is used of it.",
		func(ctx context.Context, c *call, _ nothing) (any, error) { return c.get(ctx, "/projects") }),
	define("list_databases", reads, "The databases you can see, of one project or of all, with their status.",
		func(ctx context.Context, c *call, in struct {
			Project string `json:"project,omitempty" jsonschema:"name of a project; left out, all of them"`
		}) (any, error) {
			if in.Project == "" {
				return c.get(ctx, "/databases")
			}
			return c.get(ctx, to("projects", in.Project, "databases"))
		}),
	define("describe_database", reads, "Everything about one database: version, size, shape, storage and how full it is, extensions, parameters, endpoints, how far back it can be restored, a waiting upgrade and the last operation. canManage says whether you may change it.",
		func(ctx context.Context, c *call, in onDatabase) (any, error) { return c.get(ctx, in.path()) }),
	define("preview_change", reads, "See what changing a database would do, without doing it: which operation it would be, and whether the database restarts and why. Give the values as you would to resize_database, set_extensions, set_parameters or update_database.",
		func(ctx context.Context, c *call, in struct {
			update
			Preset     *string            `json:"preset,omitempty" jsonschema:"compute size, as for resize_database"`
			Extensions *[]string          `json:"extensions,omitempty" jsonschema:"all extensions to have enabled, as for set_extensions"`
			Parameters *map[string]string `json:"parameters,omitempty" jsonschema:"all parameters that are to differ from the default, as for set_parameters"`
			State      string             `json:"state,omitempty" jsonschema:"running or stopped, as for start_database and stop_database"`
		}) (any, error) {
			body := in.body()
			maps.Copy(body, without(object{"preset": in.Preset, "state": in.State, "postgres": without(object{"extensions": in.Extensions, "parameters": in.Parameters})}))
			return c.send(ctx, http.MethodPost, in.path("preview"), body)
		}),
	define("get_metrics", reads, "CPU, memory, storage, connections, transactions, replication lag and the recoverable window of a database over time, a line for each instance, each with its limit where it has one. available is false where the cluster's Prometheus is not connected.",
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Range  string `json:"range,omitempty" jsonschema:"how far back: 1h, 6h, 24h or 7d; left out, 1h"`
			Points int    `json:"points,omitempty" jsonschema:"most points of each line, 2 to 500; left out, 20"`
		}) (any, error) {
			return c.get(ctx, in.path("metrics")+asked("range", in.Range, "points", number(cmp.Or(in.Points, 20))))
		}),
	define("get_top_queries", reads, "The statements a database spent the most time on, from pg_stat_statements, with how often they ran, how long they took and how much came from memory. Values are replaced by placeholders.",
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Order string `json:"order,omitempty" jsonschema:"total-time, mean-time, calls or rows; left out, total-time"`
			Limit int    `json:"limit,omitempty" jsonschema:"how many, 1 to 100; left out, 20"`
		}) (any, error) {
			return c.get(ctx, in.path("top-queries")+asked("order", in.Order, "limit", number(in.Limit)))
		}),
	define("get_logs", reads, "What a database logged recently, the oldest line first.",
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Severity string `json:"severity,omitempty" jsonschema:"the least serious lines to have: all, warning or error; left out, all"`
			Instance string `json:"instance,omitempty" jsonschema:"only this server, such as orders-1"`
			Since    string `json:"since,omitempty" jsonschema:"only lines after this time, with its zone, such as 2027-02-01T00:00:00Z"`
			Limit    int    `json:"limit,omitempty" jsonschema:"how many lines, the latest, 1 to 1000; left out, 100"`
		}) (any, error) {
			return c.get(ctx, in.path("logs")+asked("severity", in.Severity, "instance", in.Instance, "since", in.Since, "limit", number(cmp.Or(in.Limit, 100))))
		}),
	define("describe_schema", reads, "The tables and views of a database, with their columns, keys, indexes and estimated rows. Read it before you write SQL.",
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Schema string `json:"schema,omitempty" jsonschema:"only this schema"`
			Table  string `json:"table,omitempty" jsonschema:"only tables and views of this name"`
		}) (any, error) {
			return c.get(ctx, in.path("schema")+asked("schema", in.Schema, "table", in.Table))
		}),
	define("run_sql", reads, "Run one statement of SQL that reads, such as SELECT or EXPLAIN, and get its rows. It cannot change anything. Every statement is recorded with the person you act for.",
		func(ctx context.Context, c *call, in runs) (any, error) { return c.run(ctx, in, false) }),
	define("run_sql_write", destroys, "Run one statement of SQL that changes the database, such as INSERT, UPDATE, DELETE or CREATE TABLE. It takes effect at once. Whoever manages the database may, and the members they let: where it is refused, ask the person to have the database's owner add their email address to sqlWriters. describe_database says in sqlAccess what you may do. Every statement is recorded with the person you act for.",
		func(ctx context.Context, c *call, in runs) (any, error) { return c.run(ctx, in, true) }),
	define("list_statements", reads, "The SQL that people and agents ran in the databases of a project through Isotope, latest first. An owner sees everybody's, others their own.",
		func(ctx context.Context, c *call, in listOperations) (any, error) {
			return c.get(ctx, to("projects", in.Project, "statements")+asked("database", in.Database, "limit", number(in.Limit), "before", in.Before))
		}),
	define("list_catalog", reads, "What a database can be made of: flavors, Postgres versions with their extensions, compute presets, the parameters that can be set with what each takes, whether databases can be reached from outside the cluster, and the limits of the installation.", catalog),

	define("create_database", adds, "Create a Postgres database in a project. It counts against the project's quota; a refusal says what was asked for and what is left."+follow,
		func(ctx context.Context, c *call, in create) (any, error) {
			body := object{"name": in.Name, "preset": in.Preset, "storage": in.Storage,
				"postgres": without(object{"version": in.Version, "extensions": in.Extensions, "parameters": in.Parameters})}
			for key, v := range without(object{"flavor": in.Flavor, "shape": in.Shape, "storageGrowthLimit": in.StorageGrowthLimit, "deletionProtection": in.DeletionProtection,
				"maintenanceWindow": in.MaintenanceWindow, "exposure": in.Exposure, "backup": retention(in.RetentionDays)}) {
				body[key] = v
			}
			if in.ReadReplicas != 0 {
				body["readReplicas"] = in.ReadReplicas
			}
			return c.send(ctx, http.MethodPost, to("projects", in.Project, "databases"), body)
		}),
	define("resize_database", changes, "Give a database another compute preset. It restarts, or switches over when it is highly available."+follow,
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Preset string `json:"preset" jsonschema:"compute size, such as medium; see list_catalog"`
		}) (any, error) {
			return c.change(ctx, in.onDatabase, object{"preset": in.Preset})
		}),
	define("set_extensions", changes, "Set which extensions a database has enabled. The list replaces the present one, which describe_database returns: include those to keep. Some restart the database."+follow,
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Extensions []string `json:"extensions" jsonschema:"all extensions to have enabled; see list_catalog"`
		}) (any, error) {
			return c.change(ctx, in.onDatabase, object{"postgres": object{"extensions": orNone(in.Extensions)}})
		}),
	define("set_parameters", changes, "Set the Postgres parameters of a database that differ from the default. They replace the present ones, which describe_database returns: include those to keep. Some restart the database; list_catalog says which."+follow,
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Parameters map[string]string `json:"parameters" jsonschema:"all parameters that are to differ from the default, each value as text"`
		}) (any, error) {
			if in.Parameters == nil {
				in.Parameters = map[string]string{}
			}
			return c.change(ctx, in.onDatabase, object{"postgres": object{"parameters": in.Parameters}})
		}),
	define("update_database", changes, "Change the shape, read replicas, storage, automatic growth, backup retention, maintenance window, deletion protection, external access or SQL writers of a database. What is left out stays as it is."+follow,
		func(ctx context.Context, c *call, in update) (any, error) {
			body := in.body()
			if len(body) == 0 {
				return nil, &refusal{Message: "nothing to change was given; give at least one of shape, readReplicas, storage, storageGrowthLimit, retentionDays, maintenanceWindow, deletionProtection, exposure and sqlWriters"}
			}
			return c.change(ctx, in.onDatabase, body)
		}),

	define("stop_database", changes, "Stop a database. Applications lose it until it is started. It keeps its data, backups and endpoints, and takes storage only from the quota."+follow,
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			return c.change(ctx, in, object{"state": "stopped"})
		}),
	define("start_database", changes, "Start a stopped database."+follow,
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			return c.change(ctx, in, object{"state": "running"})
		}),
	define("delete_database", destroys, "Delete a database. Applications lose it for good. Its last changes are backed up first, and until its backups expire restore_database can make a new one from them. Refused while deletionProtection is on."+follow,
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			operation, err := c.send(ctx, http.MethodDelete, in.path(), nil)
			return object{"operation": operation}, err
		}),
	define("list_deleted_databases", reads, "The deleted databases of a project that can still be restored, and until when. Those with upgradedTo are not deleted: they are a database as it was before that major upgrade.",
		func(ctx context.Context, c *call, in inProject) (any, error) {
			return c.get(ctx, to("projects", in.Project, "deleted-databases"))
		}),

	define("issue_credential", adds, "Give an application access to a database. The connection string and password go into a Kubernetes Secret in the application's namespace. The answer has the Secret's name and namespace and never a password. The Secret has the keys uri, host, port, database, user, password and ca.crt; an application that takes its environment from the Secret finds them under these names, in lower case.",
		func(ctx context.Context, c *call, in issue) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("credentials"), object{"name": in.Name, "access": in.Access,
				"application": without(object{"namespace": in.Namespace, "secretName": in.SecretName})})
		}),
	define("rotate_credential", changes, "Replace the password of a credential, in the database and in its Secret. The application has to restart to use the new one. The answer has no password.",
		func(ctx context.Context, c *call, in onCredential) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("credentials", in.Credential, "rotate"), nil)
		}),
	define("revoke_credential", destroys, "End a credential: its open connections, its role in the database and its Secret. Tables it made stay.",
		func(ctx context.Context, c *call, in onCredential) (any, error) {
			_, err := c.send(ctx, http.MethodDelete, in.path("credentials", in.Credential), nil)
			return object{"revoked": in.Credential}, err
		}),
	define("list_credentials", reads, "Who and what has access to a database, and the Secret each application reads. It has no passwords.",
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			return c.get(ctx, in.path("credentials"))
		}),
	define("list_namespaces", reads, "The Kubernetes namespaces that credentials can be written into. A platform administrator admits others in the console.",
		func(ctx context.Context, c *call, _ nothing) (any, error) { return c.get(ctx, "/namespaces") }),

	define("create_backup", adds, "Take a named backup of a database. It is kept until it is deleted, also when the database is. Every database has daily backups besides."+follow,
		func(ctx context.Context, c *call, in newBackup) (any, error) {
			return c.send(ctx, http.MethodPost, to("projects", in.Project, "backups"), object{"name": in.Name, "database": in.Database})
		}),
	define("list_backups", reads, "The named backups of a project. How far back a database can be restored without one is in describe_database, as recovery.",
		func(ctx context.Context, c *call, in struct {
			inProject
			Database string `json:"database,omitempty" jsonschema:"only those of this database"`
		}) (any, error) {
			return c.get(ctx, to("projects", in.Project, "backups")+asked("database", in.Database))
		}),
	define("delete_backup", destroys, "Delete a named backup. It cannot be had back.",
		func(ctx context.Context, c *call, in onBackup) (any, error) {
			_, err := c.send(ctx, http.MethodDelete, to("projects", in.Project, "backups", in.Backup), nil)
			return object{"deleted": in.Backup}, err
		}),
	define("restore_database", adds, "Make a new database from a point in time or a named backup of another, which may have been deleted. The source is not touched. For a copy of the latest state use clone_database."+follow,
		func(ctx context.Context, c *call, in restore) (any, error) {
			if (in.PointInTime == "") == (in.Backup == "") {
				return nil, &refusal{Message: "give either pointInTime or backup; for a copy of the latest state use clone_database"}
			}
			return c.copy(ctx, in.clone, object{"pointInTime": in.PointInTime, "backup": in.Backup})
		}),
	define("list_restores", reads, "The restores and clones of a project: what each was made from, the time it starts from, and why one failed.",
		func(ctx context.Context, c *call, in inProject) (any, error) {
			return c.get(ctx, to("projects", in.Project, "restores"))
		}),
	define("clone_database", adds, "Make a new database with the latest state of another, for example to try something out. The source is not touched."+follow,
		func(ctx context.Context, c *call, in clone) (any, error) { return c.copy(ctx, in, object{}) }),

	define("list_pending_upgrades", reads, "The databases with a minor upgrade of Postgres that waits for their maintenance window.",
		func(ctx context.Context, c *call, _ nothing) (any, error) {
			var all struct{ Items []object }
			if err := c.server.ask(ctx, c.who, http.MethodGet, "/databases", nil, &all); err != nil {
				return nil, err
			}
			waiting := []object{}
			for _, db := range all.Items {
				if db["upgrade"] != nil {
					waiting = append(waiting, without(object{"project": db["project"], "database": db["name"], "runningVersion": db["runningVersion"], "upgrade": db["upgrade"], "notBefore": db["upgradeNotBefore"]}))
				}
			}
			return object{"items": waiting}, nil
		}),
	define("defer_upgrade", changes, "Put a waiting minor upgrade off. It comes in the first maintenance window from then on.",
		func(ctx context.Context, c *call, in struct {
			onDatabase
			Until string `json:"until" jsonschema:"time with its zone, such as 2027-02-01T00:00:00Z; one that has passed takes an earlier deferral back"`
		}) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("upgrade", "deferral"), object{"until": in.Until})
		}),
	define("apply_upgrade", changes, "Apply a waiting minor upgrade now and not in the maintenance window. It restarts the database, or switches over when it is highly available."+follow,
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("upgrade"), nil)
		}),

	define("check_upgrade", adds, "See what stands in the way of upgrading a database to another major version of Postgres, such as an extension without an image for it. Changes nothing. blockers is empty when nothing does; rehearse_upgrade then finds what only an upgrade shows.",
		func(ctx context.Context, c *call, in majorUpgrade) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("upgrade-checks"), object{"version": in.Version})
		}),
	define("rehearse_upgrade", adds, "Upgrade a copy of a database to another major version, to see whether it works and how long the database will not serve. The copy is made from the backups, counts against the project's quota, and is removed afterwards. The database itself is not touched."+follow,
		func(ctx context.Context, c *call, in majorUpgrade) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("upgrade-checks"), object{"version": in.Version, "rehearse": true})
		}),
	define("upgrade_database", destroys, "Upgrade a database to another major version. It is backed up first, and then does not serve until the upgrade is over; rehearse_upgrade says how long that takes. If the upgrade fails, the database runs the version it had, with its data as it was. After it succeeded there is no way back in place: list_deleted_databases has the database as it was before, and restore_database can make a new one from that, without what was written since. Ask the person before you do this."+follow,
		func(ctx context.Context, c *call, in majorUpgrade) (any, error) {
			return c.send(ctx, http.MethodPost, in.path("major-upgrade"), object{"version": in.Version})
		}),

	define("list_upgrade_checks", reads, "The last check and the last rehearsal of a major upgrade of a database: what stands in the way, whether the rehearsal worked, and how long the database would not serve.",
		func(ctx context.Context, c *call, in onDatabase) (any, error) {
			return c.get(ctx, in.path("upgrade-checks"))
		}),

	define("set_project_window", changes, "Set the weekly maintenance window of a project, for its databases that have none of their own. For owners of the project.",
		func(ctx context.Context, c *call, in struct {
			inProject
			window
		}) (any, error) {
			return c.send(ctx, http.MethodPatch, to("projects", in.Project), object{"maintenanceWindow": in.window})
		}),
	define("list_audit", reads, "Who did what in a project, through which agent, and what was refused, latest first.",
		func(ctx context.Context, c *call, in listOperations) (any, error) {
			return c.get(ctx, to("projects", in.Project, "audit")+asked("database", in.Database, "limit", number(in.Limit), "before", in.Before))
		}),
	define("get_operation", reads, "How far an operation is, step by step. Its phase ends as Succeeded or Failed, and message says why it failed.",
		func(ctx context.Context, c *call, in onOperation) (any, error) {
			return c.get(ctx, to("projects", in.Project, "operations", in.Operation))
		}),
	define("list_operations", reads, "What was done to the databases of a project and by whom, deleted ones too, latest first.",
		func(ctx context.Context, c *call, in listOperations) (any, error) {
			q := url.Values{}
			for key, v := range map[string]string{"database": in.Database, "before": in.Before} {
				if v != "" {
					q.Set(key, v)
				}
			}
			if in.Limit != 0 {
				q.Set("limit", strconv.Itoa(in.Limit))
			}
			return c.get(ctx, to("projects", in.Project, "operations")+"?"+q.Encode())
		}),
}

func (c *call) change(ctx context.Context, on onDatabase, change object) (any, error) {
	return c.send(ctx, http.MethodPatch, on.path(), change)
}

// copy asks for a new database made from another. The operation is that of the new database, which
// is there a moment later.
func (c *call) copy(ctx context.Context, in clone, from object) (any, error) {
	for key, v := range map[string]string{"name": in.Name, "database": in.Database, "preset": in.Preset, "shape": in.Shape, "storage": in.Storage} {
		from[key] = v
	}
	out, err := c.send(ctx, http.MethodPost, to("projects", in.Project, "restores"), without(from))
	if err != nil {
		return nil, err
	}
	id, _ := out["id"].(string)
	for range 20 {
		db, err := c.get(ctx, to("projects", in.Project, "databases", in.Name))
		if err == nil && db["operation"] != nil {
			out["operation"] = db["operation"]
			return out, nil
		}
		// The restore was accepted, whatever else goes wrong here.
		var refused *refusal
		if err != nil && (!errors.As(err, &refused) || refused.status != http.StatusNotFound) {
			break
		}
		if now, err := c.get(ctx, to("projects", in.Project, "restores", id)); err == nil && failed(now) {
			return now, nil
		}
		select {
		case <-ctx.Done():
			return out, nil
		case <-time.After(500 * time.Millisecond):
		}
	}
	out["next"] = "The new database is not there yet. Its operation will be in describe_database."
	return out, nil
}

func failed(of object) bool {
	status, _ := of["status"].(object)
	return status["phase"] == "Failed"
}

func catalog(ctx context.Context, c *call, _ nothing) (any, error) {
	var versions struct {
		Versions []struct {
			Major, Version string
			Extensions     []struct {
				Name     string
				Requires []string
			}
		}
	}
	var presets, parameters struct{ Items []object }
	var limits struct{ InForce object }
	var outside struct{ ExternalAccess bool }
	for path, out := range map[string]any{"/catalog": &versions, "/presets": &presets, "/parameters": &parameters, "/settings": &limits, "/connection-options": &outside} {
		if err := c.server.ask(ctx, c.who, http.MethodGet, path, nil, out); err != nil {
			return nil, err
		}
	}
	// The images that carry them are of no use to an agent.
	offered := []object{}
	for _, v := range versions.Versions {
		extensions := []any{}
		for _, e := range v.Extensions {
			if len(e.Requires) == 0 {
				extensions = append(extensions, e.Name)
			} else {
				extensions = append(extensions, object{"name": e.Name, "requires": e.Requires})
			}
		}
		offered = append(offered, object{"version": v.Major, "release": v.Version, "extensions": extensions})
	}
	sizes := []object{}
	for _, p := range presets.Items {
		sizes = append(sizes, object{"name": p["name"], "cpu": p["cpu"], "memory": p["memory"]})
	}
	return object{"flavors": []object{{"name": "standard"}, {"name": "vector", "about": "has the vector extension, and memory settings for it"}},
		"versions": offered, "presets": sizes, "parameters": parameters.Items, "limits": limits.InForce, "externalAccess": outside.ExternalAccess}, nil
}

func retention(days *int32) object {
	if days == nil {
		return nil
	}
	return object{"retentionDays": *days}
}

func orNone(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// without leaves out what was not given. A pointer to an empty text was given.
func without(o object) object {
	maps.DeleteFunc(o, func(_ string, v any) bool { return v == nil || reflect.ValueOf(v).IsZero() })
	return o
}

// asked makes a query of names and values, without those that are empty.
func asked(pairs ...string) string {
	q := url.Values{}
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			q.Set(pairs[i], pairs[i+1])
		}
	}
	return "?" + q.Encode()
}

func number(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}
