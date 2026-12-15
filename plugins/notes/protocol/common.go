package protocol

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"

	"github.com/mslxl/natcatty/plugins/notes/engine"
)

type bridgeError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type bridgeEnvelope struct {
	OK    bool         `json:"ok"`
	Data  any          `json:"data,omitempty"`
	Error *bridgeError `json:"error,omitempty"`
}

func bridgeSuccess(data any) []byte {
	value, _ := json.Marshal(bridgeEnvelope{OK: true, Data: data})
	if len(value) > 64<<10 {
		return bridgeFailure(engine.KindTooLarge, "bridge response exceeds 64 KiB")
	}
	return value
}

func bridgeFailure(kind engine.Kind, message string) []byte {
	value, _ := json.Marshal(bridgeEnvelope{
		OK: false, Error: &bridgeError{Code: string(kind), Message: message},
	})
	return value
}

func respondBridge(err error) []byte {
	if typed, ok := err.(*engine.Error); ok {
		return bridgeFailure(typed.Kind, typed.Message)
	}
	return bridgeFailure(engine.KindInternal, "Note operation failed")
}

func decodeArgs(data []byte, target any) error {
	return decodeArgsMode(data, target, false)
}

func decodeStrictArgs(data []byte, target any) error {
	return decodeArgsMode(data, target, true)
}

func decodeArgsMode(data []byte, target any, strict bool) error {
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	return decodeValue(data, target, strict)
}

func decodeStrictJSON(data []byte, target any) error {
	return decodeValue(data, target, true)
}

func decodeValue(data []byte, target any, strict bool) error {
	if !utf8.Valid(data) {
		return failInput("arguments are invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(target); err != nil {
		return failInput("arguments are invalid")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return failInput("arguments contain trailing data")
	}
	return nil
}

func failInput(message string) error {
	return &engine.Error{Kind: engine.KindBadRequest, Message: message}
}

func fails(kind engine.Kind, message string) error {
	return &engine.Error{Kind: kind, Message: message}
}

func yes(value bool) *bool { return &value }

func stringOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func boundedMessage(message string, limit int) string {
	if len(message) <= limit {
		return message
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(message[cut]) {
		cut--
	}
	return message[:cut]
}
