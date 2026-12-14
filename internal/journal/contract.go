package journal

import (
	"context"
	"encoding/json"
	"time"
)

type WALRecordKind string

const (
	Claim   WALRecordKind = "claim"
	Release WALRecordKind = "release"
)

type ResourceClaim struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Target   string          `json:"target,omitempty"`
	PID      int             `json:"pid,omitempty"`
	Identity string          `json:"identity,omitempty"`
	Path     string          `json:"path,omitempty"`
	Receipt  json.RawMessage `json:"receipt,omitempty"`
}

type WALEntry struct {
	At       time.Time     `json:"at"`
	Kind     WALRecordKind `json:"kind"`
	Resource ResourceClaim `json:"resource"`
}

type RecoveryReport struct {
	Recovered []string          `json:"recovered,omitempty"`
	Failed    map[string]string `json:"failed,omitempty"`
	Corrupt   int               `json:"corrupt"`
}

type WALStore struct {
	Dir     string
	Restore func(context.Context, ResourceClaim) error
}
