package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/splittingatom/isotope/api/v1alpha1"
	"github.com/splittingatom/isotope/internal/history"
	"github.com/splittingatom/isotope/internal/identity"
	"github.com/splittingatom/isotope/internal/operation"
)

type entryKey struct{}

// audited records every request that is not only a question: before it is done, and again with
// what became of it. Version 1 asks nobody for approval, so this record is what stands in for
// it, and without it nothing is done.
func (s *server) audited(api huma.API, action string) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		who := caller(ctx.Context())
		entry := &history.Entry{PersonID: who.Person.ID, PersonName: who.Person.Name, Agent: who.Agent, TokenID: who.TokenID, Action: action,
			Project: ctx.Param("project"), Database: ctx.Param("database"), Target: ctx.Param("name") + ctx.Param("backup") + ctx.Param("id")}
		var err error
		if entry.Seq, err = s.History.Begin(ctx.Context(), *entry); err != nil {
			s.log.Error("an action was refused because it cannot be recorded", "action", action, "error", err)
			_ = huma.WriteErr(api, ctx, http.StatusServiceUnavailable, "nothing can be changed right now, because every change is recorded and the history cannot be written; databases are not affected; try again shortly")
			return
		}
		next(huma.WithValue(ctx, entryKey{}, entry))
		switch status := ctx.Status(); {
		case status >= http.StatusInternalServerError:
			entry.Outcome = "failed"
		case status >= http.StatusBadRequest:
			entry.Outcome = "refused"
			if entry.Message == "" {
				entry.Message = "The request was malformed."
			}
		default:
			entry.Outcome = "done"
		}
		// Whoever asked may have gone away. The record is made all the same.
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx.Context()), 5*time.Second)
		defer cancel()
		if err := s.History.End(end, *entry); err != nil {
			s.log.Error("the outcome of an action was not recorded", "action", action, "entry", entry.Seq, "outcome", entry.Outcome, "error", err)
		}
		if s.LogAudit {
			s.log.Info("audit", "record", "audit", "action", action, "person_id", entry.PersonID, "person", entry.PersonName, "agent", entry.Agent, "token_id", entry.TokenID, "project", entry.Project,
				"database", entry.Database, "target", entry.Target, "detail", entry.Detail, "operation", entry.Operation, "outcome", entry.Outcome, "message", entry.Message)
		}
	}
}

// note adds to the audit entry of the request. What it is given is shown, so never a secret.
func note(ctx context.Context, change func(*history.Entry)) {
	if e, ok := ctx.Value(entryKey{}).(*history.Entry); ok {
		change(e)
	}
}

func requester(who identity.Principal) v1alpha1.Requester {
	name := who.Person.Name
	if name == "" {
		name = who.Person.ID
	}
	return v1alpha1.Requester{Kind: "person", ID: who.Person.ID, Name: name, Agent: who.Agent}
}

// differences says what changed between two specs of a database, in the words of the API.
func differences(before, after *v1alpha1.DatabaseSpec) string {
	var said []string
	add := func(name string, was, is any) {
		if a, b := fmt.Sprint(was), fmt.Sprint(is); a != b {
			said = append(said, fmt.Sprintf("%s: %s → %s", name, a, b))
		}
	}
	listed := func(items []string) string { return cmp.Or(strings.Join(items, ", "), "none") }
	limit := func(s *v1alpha1.DatabaseSpec) string {
		if s.StorageGrowthLimit == nil {
			return "none"
		}
		return s.StorageGrowthLimit.String()
	}
	protection := func(s *v1alpha1.DatabaseSpec) string {
		if s.DeletionProtection == nil {
			return "default"
		}
		return fmt.Sprint(*s.DeletionProtection)
	}
	window := func(s *v1alpha1.DatabaseSpec) string {
		if s.MaintenanceWindow == nil {
			return "the project's"
		}
		return s.MaintenanceWindow.Day + " " + s.MaintenanceWindow.StartUTC
	}
	add("state", before.State, after.State)
	add("preset", before.Preset, after.Preset)
	add("storage", before.Storage.String(), after.Storage.String())
	add("storageGrowthLimit", limit(before), limit(after))
	add("shape", before.Shape, after.Shape)
	add("readReplicas", before.ReadReplicas, after.ReadReplicas)
	add("deletionProtection", protection(before), protection(after))
	add("backup.retentionDays", before.Backup.RetentionDays, after.Backup.RetentionDays)
	add("maintenanceWindow", window(before), window(after))
	add("upgradeNotBefore", timeText(before.UpgradeNotBefore), timeText(after.UpgradeNotBefore))
	add("sqlWriters", listed(before.SQLWriters), listed(after.SQLWriters))
	add("exposure.external", before.Exposure.External, after.Exposure.External)
	add("exposure.allowedAddresses", listed(before.Exposure.AllowedAddresses), listed(after.Exposure.AllowedAddresses))
	if b, a := before.Postgres, after.Postgres; b != nil && a != nil {
		add("postgres.version", b.Version, a.Version)
		add("postgres.release", cmp.Or(b.Release, "none"), cmp.Or(a.Release, "none"))
		add("postgres.extensions", listed(b.Extensions), listed(a.Extensions))
		// The names only: a value is whatever somebody typed.
		var changed []string
		for name, value := range a.Parameters {
			if was, ok := b.Parameters[name]; !ok || was != value {
				changed = append(changed, name)
			}
		}
		for name := range b.Parameters {
			if _, ok := a.Parameters[name]; !ok {
				changed = append(changed, name)
			}
		}
		if slices.Sort(changed); len(changed) > 0 {
			said = append(said, "postgres.parameters: "+strings.Join(changed, ", "))
		}
	}
	return strings.Join(said, "; ")
}

func timeText(t *metav1.Time) string {
	if t.IsZero() {
		return "none"
	}
	return t.UTC().Format(time.RFC3339)
}

func described(n NewDatabase) string {
	text := fmt.Sprintf("Postgres %s, preset %s, storage %s", n.Postgres.Version, n.Preset, n.Storage)
	if n.Flavor != "" {
		text += ", flavor " + n.Flavor
	}
	if n.Shape != "" {
		text += ", " + n.Shape
	}
	return text
}

// stampChange names the operation that a changed spec becomes, or returns nothing when the spec
// is what it was.
func stampChange(who identity.Principal, before, db *v1alpha1.Database) string {
	kind := operation.TypeOf(&before.Spec, &db.Spec)
	if kind == "" {
		return ""
	}
	name := operation.Change(db, before.Generation+1)
	operation.Stamp(db, operation.Request{Operation: name, Type: kind, Requester: requester(who)})
	return name
}
