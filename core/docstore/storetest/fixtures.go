package storetest

import (
	"encoding/json"

	"github.com/hblabs-co/kit/core/docstore"
)

// Fixture documents and collection names for driver tests: shaped like
// what a service stores (typed string states, fixed-width times, raw JSON
// payloads), without belonging to one.
const (
	ColOrgs      = "orgs"
	ColJobs      = "jobs"
	ColRunEvents = "run_events"
	ColSessions  = "sessions"
	ColWorkers   = "workers"
)

type JobState string

const (
	JobQueued    JobState = "queued"
	JobAssigned  JobState = "assigned"
	JobRunning   JobState = "running"
	JobSucceeded JobState = "succeeded"
)

type Org struct {
	ID        string        `json:"id"`
	CreatedAt docstore.Time `json:"createdAt"`
}

type Job struct {
	ID        string        `json:"id"`
	OrgID     string        `json:"orgId"`
	State     JobState      `json:"state"`
	Attempts  int           `json:"attempts"`
	CreatedAt docstore.Time `json:"createdAt"`
}

type RunEvent struct {
	ID      string          `json:"id"`
	RunID   string          `json:"runId"`
	JobID   string          `json:"jobId"`
	Seq     int             `json:"seq"`
	At      docstore.Time   `json:"at"`
	Type    string          `json:"type"`
	Summary string          `json:"summary,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type Session struct {
	ID string `json:"id"`
}
