package vdp

import (
	"encoding/json"

	"voodoo/internal/graph"
)

const (
	Version       = 1
	MaxFrameBytes = 1 << 20
	PipePrefix    = `\\.\pipe\voodoo-vdp-`

	MethodHello       = "vdp.hello"
	MethodQuery       = "graph.query"
	MethodRead        = "state.read"
	MethodWrite       = "state.write"
	MethodSubscribe   = "state.subscribe"
	MethodUnsubscribe = "state.unsubscribe"
	MethodInvoke      = "action.invoke"
	MethodEvent       = "event.emit"
	MethodRollback    = "rollback"
	MethodClose       = "vdp.close"
)

type Frame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type Capability struct {
	Name    string          `json:"name"`
	Version uint32          `json:"version"`
	Schema  json.RawMessage `json:"schema,omitempty"`
}

type Hello struct {
	Version int    `json:"version"`
	Session string `json:"session"`
	Token   string `json:"token"`
}

type Welcome struct {
	Version      int          `json:"version"`
	Driver       string       `json:"driver"`
	Capabilities []Capability `json:"capabilities"`
}

type Query = graph.Selector
type Read = graph.CellRef
type Write = graph.Write
type Invoke = graph.Action
type Effect = graph.Effect

type Subscribe struct {
	ID     string             `json:"id"`
	Filter graph.Subscription `json:"filter"`
}

type Unsubscribe struct {
	ID string `json:"id"`
}

type Event struct {
	Subscription string      `json:"subscription"`
	Event        graph.Event `json:"event"`
}

type Rollback struct {
	UndoID string `json:"undoId"`
}

type RollbackResult struct {
	Restored bool `json:"restored"`
}
