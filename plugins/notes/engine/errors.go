package engine

import (
	"errors"
	"fmt"
)

var (
	ErrKVTooLarge = errors.New("plugin storage value or response is too large")
	ErrKVQuota    = errors.New("plugin storage quota exceeded")
	ErrKVNotFound = errors.New("plugin storage key not found")
)

// Kind is the stable error vocabulary shared by the bridge, service, and MCP
// surfaces. Transport-specific adapters map it to their own envelopes.
type Kind string

const (
	KindBadRequest      Kind = "bad_request"
	KindNotFound        Kind = "not_found"
	KindConflict        Kind = "conflict"
	KindTooLarge        Kind = "too_large"
	KindUnsupportedType Kind = "unsupported_type"
	KindQuota           Kind = "quota"
	KindCorrupt         Kind = "corrupt"
	KindBusy            Kind = "busy"
	KindDenied          Kind = "denied"
	KindCancelled       Kind = "cancelled"
	KindUnavailable     Kind = "unavailable"
	KindInternal        Kind = "internal"
)

type Error struct {
	Kind    Kind
	Message string
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func fail(kind Kind, format string, args ...any) error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

func kindOf(err error) Kind {
	if typed, ok := err.(*Error); ok {
		return typed.Kind
	}
	return KindInternal
}
