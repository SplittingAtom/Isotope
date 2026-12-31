package engine

import (
	"time"
)

// MetricName is what a series is about.
type MetricName string

// The series there are for every database.
const (
	CPU               MetricName = "cpu"
	Memory            MetricName = "memory"
	Storage           MetricName = "storage"
	Connections       MetricName = "connections"
	Transactions      MetricName = "transactions"
	ReplicationLag    MetricName = "replication-lag"
	RecoverableWindow MetricName = "recoverable-window"
)

// Series is something the cluster's Prometheus knows about a database over time.
type Series struct {
	Name  MetricName
	Unit  string
	Query func(window time.Duration) string // With a line for each instance, by the label pod.
	// Limit is what the values cannot go above, or 0. LimitQuery asks Prometheus for it.
	Limit      float64
	LimitQuery string
}

// QueryOrder is what the top queries are at the top of.
type QueryOrder string

// The orders there are.
const (
	ByTotalTime QueryOrder = "total-time"
	ByMeanTime  QueryOrder = "mean-time"
	ByCalls     QueryOrder = "calls"
	ByRows      QueryOrder = "rows"
)

// TopQueries are the statements a database spent the most on.
type TopQueries struct {
	// Since is when counting began.
	Since   *time.Time
	Queries []Query
}

// Query is a statement, with placeholders for its values, and what all its runs took.
type Query struct {
	ID, Text, Role        string
	Calls, Rows           int64
	Total, Mean, Max      time.Duration
	BlocksHit, BlocksRead int64
}

// LogQuery says which lines of the log to read.
type LogQuery struct {
	// Instance is one server, or empty for all.
	Instance string
	Since    time.Time
	Limit    int
	Severity Severity
}

// Severity is the least serious lines to read.
type Severity string

// The severities there are.
const (
	AllSeverities Severity = "all"
	Warnings      Severity = "warning"
	Errors        Severity = "error"
)

// LogLine is a line of a database's log.
type LogLine struct {
	Time                                                       time.Time
	Instance, Severity, Message, Detail, Hint, Statement, Code string
	User, Application                                          string
}
