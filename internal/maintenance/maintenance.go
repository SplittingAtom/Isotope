// Package maintenance says when work that interrupts a database may start.
package maintenance

import (
	"hash/fnv"
	"time"

	"github.com/splittingatom/isotope/api/v1alpha1"
)

const (
	// Open is how long after its start a window lets work begin. What has begun is finished.
	Open = time.Hour
	// spread is the part of it over which the databases that share a window begin, so that they
	// do not all restart together.
	spread = 30
	week   = 7 * 24 * time.Hour
)

// fallback applies where neither the database nor its project has a window.
var fallback = v1alpha1.MaintenanceWindow{Day: "sunday", StartUTC: "02:00"}

var days = map[string]time.Weekday{"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
	"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday}

// Window is the one that applies to a database.
func Window(db *v1alpha1.Database, p *v1alpha1.Project) v1alpha1.MaintenanceWindow {
	switch {
	case db.Spec.MaintenanceWindow != nil:
		return *db.Spec.MaintenanceWindow
	case p != nil && p.Spec.MaintenanceWindow != nil:
		return *p.Spec.MaintenanceWindow
	}
	return fallback
}

// Next is the first time from a moment on at which work on a database may start. Within an open
// window that is the moment itself.
func Next(w v1alpha1.MaintenanceWindow, db *v1alpha1.Database, from time.Time) time.Time {
	from = from.UTC()
	at, err := time.Parse("15:04", w.StartUTC)
	if err != nil {
		at, _ = time.Parse("15:04", fallback.StartUTC)
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(db.UID))
	begins := time.Date(from.Year(), from.Month(), from.Day()+int(days[w.Day]-from.Weekday()), at.Hour(), at.Minute(), 0, 0, time.UTC)
	// One of last week can still be open, across midnight on Saturday.
	begins = begins.Add(-week)
	for !from.Before(begins.Add(Open)) {
		begins = begins.Add(week)
	}
	if own := begins.Add(time.Duration(hash.Sum32()%spread) * time.Minute); from.Before(own) {
		return own
	}
	return from
}
