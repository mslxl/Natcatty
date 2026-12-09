// Package dialog defines the app-side contract for nct.dialog.
//
// The untrusted worker never shows a dialog. It sends one JSON request and the
// app validates it, presents a native desktop dialog, and returns the user's
// answer. This package holds the upstream-compatible wire shapes, the form
// rules (Electron's normalizeDialogFormSpec), and the no-window defaults, so
// the runtime bridge and the desktop shell share one definition.
package dialog

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// Timeout is how long the app waits for the user before rejecting the script.
const Timeout = 120 * time.Second

// TimeoutMessage is the exact failure a dialog that never answers reports.
const TimeoutMessage = "Dialog timed out"

// CancelledMessage is the exact failure a dialog the user dismisses reports.
const CancelledMessage = "Dialog cancelled"

// ErrNoWindow reports that no desktop window is available to present a
// dialog. The runtime turns it into the upstream no-renderer defaults.
var ErrNoWindow = errors.New("nct: no dialog window is available")

// Kind is one nct.dialog method.
type Kind string

const (
	KindAlert       Kind = "alert"
	KindConfirm     Kind = "confirm"
	KindPrompt      Kind = "prompt"
	KindForm        Kind = "form"
	KindWaitTimeout Kind = "waitForTimeout"
)

// Request is one validated dialog the app must present.
type Request struct {
	Kind      Kind
	Message   string
	Default   string
	Sensitive bool
	// Form is set for KindForm. select, radio, and checkbox are convenience
	// helpers built on form, so the app renders only this shape.
	Form *Form
}

// Form is a validated form dialog.
type Form struct {
	Title       string
	Message     string
	SubmitLabel string
	CancelLabel string
	Fields      []Field
}

// FieldType is one upstream form field type.
type FieldType string

const (
	FieldSelect   FieldType = "select"
	FieldCheckbox FieldType = "checkbox"
	FieldRadio    FieldType = "radio"
	FieldTextarea FieldType = "textarea"
	FieldNumber   FieldType = "number"
)

// Field is one validated form field. Default carries the field's default:
// string for text/select/radio, bool for checkbox, float64 for number.
type Field struct {
	Type        FieldType
	Name        string
	Label       string
	Placeholder string
	Description string
	Required    bool
	Default     any
	Options     []Option
	Min         *float64
	Max         *float64
	Step        *float64
	VisibleWhen *VisibleWhen
}

// Option is one select or radio choice.
type Option struct {
	Label       string
	Value       string
	Description string
	Disabled    bool
}

// VisibleWhen shows a field only while an earlier field matches. Exactly one
// operator is set.
type VisibleWhen struct {
	Field    string
	Operator string
	Value    any
}

// Answer is the user's raw answer. Canceled distinguishes a dismissed dialog
// from an empty form submission.
type Answer struct {
	Confirmed bool
	Text      string
	Values    map[string]any
	Canceled  bool
}

// Decode parses one method's host-call value and validates it. value is the
// JSON text the engine produced for the method's arguments.
func Decode(method, value string) (Request, error) {
	switch method {
	case "dialog.alert", "dialog.confirm":
		var wire struct {
			Message string `json:"message"`
		}
		if err := decodeObject(value, &wire); err != nil {
			return Request{}, fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
		kind := KindAlert
		if method == "dialog.confirm" {
			kind = KindConfirm
		}
		return Request{Kind: kind, Message: wire.Message}, nil
	case "dialog.prompt":
		var wire struct {
			Message      string `json:"message"`
			DefaultValue string `json:"defaultValue"`
			Sensitive    bool   `json:"sensitive"`
		}
		if err := decodeObject(value, &wire); err != nil {
			return Request{}, fmt.Errorf("nct: invalid %s params: %w", method, err)
		}
		return Request{
			Kind: KindPrompt, Message: wire.Message,
			Default: wire.DefaultValue, Sensitive: wire.Sensitive,
		}, nil
	case "dialog.form":
		form, err := decodeForm(value)
		if err != nil {
			return Request{}, err
		}
		return Request{Kind: KindForm, Form: form}, nil
	default:
		return Request{}, fmt.Errorf("Unsupported script API method: %s", method)
	}
}

func decodeObject(value string, target any) error {
	value = strings.TrimSpace(value)
	if value == "" || value == "null" {
		return nil
	}
	return json.Unmarshal([]byte(value), target)
}

// rawForm mirrors the upstream form spec. Fields are kept raw so presence
// (required, default, visibleWhen operators) can be distinguished.
type rawForm struct {
	Title       string            `json:"title"`
	Message     string            `json:"message"`
	SubmitLabel string            `json:"submitLabel"`
	CancelLabel string            `json:"cancelLabel"`
	Fields      []json.RawMessage `json:"fields"`
}

type rawField struct {
	Type        string            `json:"type"`
	Name        string            `json:"name"`
	Label       string            `json:"label"`
	Placeholder string            `json:"placeholder"`
	Description string            `json:"description"`
	Required    *bool             `json:"required"`
	Default     json.RawMessage   `json:"defaultValue"`
	Options     []json.RawMessage `json:"options"`
	Min         json.RawMessage   `json:"min"`
	Max         json.RawMessage   `json:"max"`
	Step        json.RawMessage   `json:"step"`
	VisibleWhen json.RawMessage   `json:"visibleWhen"`
}

func decodeForm(value string) (*Form, error) {
	var wire rawForm
	if err := decodeObject(value, &wire); err != nil {
		return nil, fmt.Errorf("nct: invalid dialog.form params: %w", err)
	}
	if len(wire.Fields) == 0 {
		return nil, errors.New("nct: dialog.form requires at least one field")
	}
	form := &Form{
		Title: wire.Title, Message: wire.Message,
		SubmitLabel: wire.SubmitLabel, CancelLabel: wire.CancelLabel,
	}
	seen := make(map[string]int, len(wire.Fields))
	for index, raw := range wire.Fields {
		field, err := decodeField(raw)
		if err != nil {
			return nil, fmt.Errorf("nct: dialog.form field %d: %w", index, err)
		}
		if _, exists := seen[field.Name]; exists {
			return nil, fmt.Errorf("nct: dialog.form field name %q is duplicated", field.Name)
		}
		if field.VisibleWhen != nil {
			if earlier, ok := seen[field.VisibleWhen.Field]; !ok || earlier >= index {
				return nil, fmt.Errorf(
					"nct: dialog.form field %q visibleWhen must reference an earlier field",
					field.Name)
			}
		}
		seen[field.Name] = index
		form.Fields = append(form.Fields, field)
	}
	return form, nil
}

func decodeField(raw json.RawMessage) (Field, error) {
	var wire rawField
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Field{}, fmt.Errorf("invalid field: %w", err)
	}
	field := Field{
		Type: FieldType(wire.Type), Name: strings.TrimSpace(wire.Name),
		Label: wire.Label, Placeholder: wire.Placeholder, Description: wire.Description,
	}
	switch field.Type {
	case FieldSelect, FieldCheckbox, FieldRadio, FieldTextarea, FieldNumber:
	default:
		return Field{}, fmt.Errorf("unsupported type %q", wire.Type)
	}
	if field.Name == "" {
		return Field{}, errors.New("name must not be empty")
	}
	switch field.Name {
	case "__proto__", "prototype", "constructor":
		return Field{}, fmt.Errorf("name %q is reserved", field.Name)
	}
	// checkbox is optional by default; every other type is required.
	field.Required = field.Type != FieldCheckbox
	if wire.Required != nil {
		field.Required = *wire.Required
	}
	switch field.Type {
	case FieldNumber:
		if err := decodeNumberField(&field, wire); err != nil {
			return Field{}, err
		}
	case FieldCheckbox:
		// Upstream Boolean()-coerces a checkbox default.
		field.Default = jsBoolean(wire.Default)
	case FieldTextarea:
		field.Default = jsString(wire.Default)
	case FieldSelect, FieldRadio:
		options, err := decodeOptions(wire.Options)
		if err != nil {
			return Field{}, err
		}
		field.Options = options
		// Upstream falls back to the first enabled option when the default
		// is missing, disabled, or absent from the options.
		field.Default = choiceDefault(options, wire.Default)
	}
	visibleWhen, err := decodeVisibleWhen(wire.VisibleWhen)
	if err != nil {
		return Field{}, fmt.Errorf("field %q: %w", field.Name, err)
	}
	field.VisibleWhen = visibleWhen
	return field, nil
}

// decodeNumberField applies upstream's Number() coercion: numeric strings and
// booleans are accepted, and "" or null means the value is unset.
func decodeNumberField(field *Field, wire rawField) error {
	minimum, hasMin, err := decodeOptionalNumber(wire.Min, "min", field.Name)
	if err != nil {
		return err
	}
	if hasMin {
		field.Min = &minimum
	}
	maximum, hasMax, err := decodeOptionalNumber(wire.Max, "max", field.Name)
	if err != nil {
		return err
	}
	if hasMax {
		field.Max = &maximum
	}
	step, hasStep, err := decodeOptionalNumber(wire.Step, "step", field.Name)
	if err != nil {
		return err
	}
	if hasStep {
		if step <= 0 {
			return fmt.Errorf("field %q step must be positive", field.Name)
		}
		field.Step = &step
	}
	defaultValue, hasDefault, err := decodeOptionalNumber(wire.Default, "defaultValue", field.Name)
	if err != nil {
		return err
	}
	if hasDefault {
		field.Default = defaultValue
	}
	return validateNumberField(*field)
}

func decodeOptionalNumber(raw json.RawMessage, label, name string) (float64, bool, error) {
	if isEmptyJSON(raw) {
		return 0, false, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false, fmt.Errorf("field %q %s must be a number", name, label)
	}
	if value == nil {
		return 0, false, nil
	}
	if text, ok := value.(string); ok {
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, false, nil
		}
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, false, fmt.Errorf("field %q %s must be a finite number", name, label)
		}
		value = parsed
	}
	number, ok := toNumber(value)
	if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false, fmt.Errorf("field %q %s must be a finite number", name, label)
	}
	return number, true, nil
}

func isEmptyJSON(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null"
}

// jsString mirrors JavaScript's String() for the scalar values a form spec
// carries.
func jsString(raw json.RawMessage) string {
	if isEmptyJSON(raw) {
		return ""
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return jsStringValue(value)
}

func jsStringValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return fmt.Sprint(typed)
	}
}

// jsBoolean mirrors JavaScript's Boolean().
func jsBoolean(raw json.RawMessage) bool {
	if isEmptyJSON(raw) {
		return false
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return false
	}
	return jsBooleanValue(value)
}

func jsBooleanValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	default:
		return true
	}
}

func choiceDefault(options []Option, raw json.RawMessage) string {
	text := jsString(raw)
	for _, option := range options {
		if !option.Disabled && option.Value == text {
			return text
		}
	}
	for _, option := range options {
		if !option.Disabled {
			return option.Value
		}
	}
	return ""
}

func decodeOptions(raws []json.RawMessage) ([]Option, error) {
	options := make([]Option, 0, len(raws))
	values := make(map[string]bool, len(raws))
	enabled := 0
	for _, raw := range raws {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			options = append(options, Option{Label: text, Value: text})
			if text == "" {
				return nil, errors.New("option value must not be empty")
			}
			if values[text] {
				return nil, fmt.Errorf("option value %q is duplicated", text)
			}
			values[text] = true
			enabled++
			continue
		}
		var wire struct {
			Label       string `json:"label"`
			Value       string `json:"value"`
			Description string `json:"description"`
			Disabled    bool   `json:"disabled"`
		}
		if err := json.Unmarshal(raw, &wire); err != nil {
			return nil, errors.New("option must be a string or {label, value}")
		}
		if wire.Value == "" {
			return nil, errors.New("option value must not be empty")
		}
		if values[wire.Value] {
			return nil, fmt.Errorf("option value %q is duplicated", wire.Value)
		}
		values[wire.Value] = true
		if !wire.Disabled {
			enabled++
		}
		options = append(options, Option{
			Label: wire.Label, Value: wire.Value,
			Description: wire.Description, Disabled: wire.Disabled,
		})
	}
	if enabled == 0 {
		return nil, errors.New("at least one enabled option is required")
	}
	return options, nil
}

func validateNumberField(field Field) error {
	if field.Min != nil && field.Max != nil && *field.Min > *field.Max {
		return fmt.Errorf("field %q min must not exceed max", field.Name)
	}
	if value, ok := fieldDefaultNumber(field); ok {
		if field.Min != nil && value < *field.Min {
			return fmt.Errorf("field %q default is below min", field.Name)
		}
		if field.Max != nil && value > *field.Max {
			return fmt.Errorf("field %q default is above max", field.Name)
		}
		// Upstream only checks step alignment when min is set; the default
		// itself is otherwise the step base.
		if field.Step != nil && field.Min != nil && !aligned(value, *field.Min, *field.Step) {
			return fmt.Errorf("field %q default is not aligned to step", field.Name)
		}
	}
	return nil
}

func decodeVisibleWhen(raw json.RawMessage) (*VisibleWhen, error) {
	if isEmptyJSON(raw) {
		return nil, nil
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errors.New("visibleWhen must be an object")
	}
	name := strings.TrimSpace(jsString(wire["field"]))
	if name == "" {
		return nil, errors.New("visibleWhen.field must be a non-empty string")
	}
	found := ""
	for _, operator := range []string{"equals", "notEquals", "truthy", "falsy"} {
		if _, ok := wire[operator]; ok {
			if found != "" {
				return nil, errors.New("visibleWhen must use exactly one operator")
			}
			found = operator
		}
	}
	if found == "" {
		return nil, errors.New("visibleWhen must use exactly one operator")
	}
	when := &VisibleWhen{Field: name, Operator: found}
	if found == "truthy" || found == "falsy" {
		var flag bool
		if err := json.Unmarshal(wire[found], &flag); err != nil || !flag {
			return nil, fmt.Errorf("visibleWhen %s must be true", found)
		}
		return when, nil
	}
	var value any
	if err := json.Unmarshal(wire[found], &value); err != nil {
		return nil, fmt.Errorf("visibleWhen %s must be a string, number, or boolean", found)
	}
	switch typed := value.(type) {
	case string, bool:
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil, fmt.Errorf("visibleWhen %s must be a string, number, or boolean", found)
		}
	default:
		return nil, fmt.Errorf("visibleWhen %s must be a string, number, or boolean", found)
	}
	when.Value = value
	return when, nil
}

// Visible reports whether field is shown for the submitted values of its
// earlier fields. values holds the already-accepted visible fields.
func Visible(field Field, values map[string]any) bool {
	if field.VisibleWhen == nil {
		return true
	}
	when := field.VisibleWhen
	current := values[when.Field]
	switch when.Operator {
	case "truthy":
		return truthy(current)
	case "falsy":
		return !truthy(current)
	case "equals":
		return equalValues(current, when.Value)
	case "notEquals":
		return !equalValues(current, when.Value)
	}
	return false
}

// Apply validates one form submission and returns the object nct.dialog.form
// resolves. Hidden fields are not validated and are omitted; visible fields
// are defaulted, coerced, and range-checked following upstream.
func Apply(form *Form, values map[string]any) (map[string]any, error) {
	if form == nil {
		return map[string]any{}, nil
	}
	result := make(map[string]any, len(form.Fields))
	for _, field := range form.Fields {
		if !Visible(field, result) {
			continue
		}
		raw, present := values[field.Name]
		value, include, err := applyField(field, raw, present)
		if err != nil {
			return nil, err
		}
		if include {
			result[field.Name] = value
		}
	}
	return result, nil
}

func applyField(field Field, raw any, present bool) (any, bool, error) {
	switch field.Type {
	case FieldCheckbox:
		if !present {
			value, _ := field.Default.(bool)
			if field.Required && !value {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return value, true, nil
		}
		checked, ok := raw.(bool)
		if !ok {
			return nil, false, fmt.Errorf("field %q must be a boolean", field.Name)
		}
		if field.Required && !checked {
			return nil, false, fmt.Errorf("field %q is required", field.Name)
		}
		return checked, true, nil
	case FieldNumber:
		if !present || raw == nil {
			if fallback, ok := fieldDefaultNumber(field); ok {
				return fallback, true, nil
			}
			if field.Required {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return nil, false, nil
		}
		if text, ok := raw.(string); ok && strings.TrimSpace(text) == "" {
			if field.Required {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return nil, false, nil
		}
		number, ok := toNumber(raw)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, false, fmt.Errorf("field %q must be a finite number", field.Name)
		}
		if field.Min != nil && number < *field.Min {
			return nil, false, fmt.Errorf("field %q is below min", field.Name)
		}
		if field.Max != nil && number > *field.Max {
			return nil, false, fmt.Errorf("field %q is above max", field.Name)
		}
		if field.Step != nil && !aligned(number, stepBase(field), *field.Step) {
			return nil, false, fmt.Errorf("field %q is not aligned to step", field.Name)
		}
		return number, true, nil
	case FieldSelect, FieldRadio:
		if !present {
			fallback, _ := field.Default.(string)
			if fallback == "" && field.Required {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return fallback, true, nil
		}
		text, ok := raw.(string)
		if !ok {
			text = jsStringValue(raw)
		}
		if strings.TrimSpace(text) == "" {
			if field.Required {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return "", true, nil
		}
		// Upstream validates option values when the spec is normalized; a
		// submitted value is not re-checked against the option list.
		return text, true, nil
	case FieldTextarea:
		if !present {
			fallback, _ := field.Default.(string)
			if strings.TrimSpace(fallback) == "" && field.Required {
				return nil, false, fmt.Errorf("field %q is required", field.Name)
			}
			return fallback, true, nil
		}
		text, ok := raw.(string)
		if !ok {
			text = jsStringValue(raw)
		}
		if strings.TrimSpace(text) == "" && field.Required {
			return nil, false, fmt.Errorf("field %q is required", field.Name)
		}
		return text, true, nil
	}
	return nil, false, fmt.Errorf("field %q has an unsupported type", field.Name)
}

func stepBase(field Field) float64 {
	if field.Min != nil {
		return *field.Min
	}
	if value, ok := fieldDefaultNumber(field); ok {
		return value
	}
	return 0
}

// DefaultResult is the upstream no-renderer answer for request.
func DefaultResult(request Request) any {
	switch request.Kind {
	case KindConfirm:
		return false
	case KindPrompt:
		return request.Default
	case KindForm:
		return map[string]any{}
	case KindWaitTimeout:
		return "abort"
	}
	return nil
}

// StopResult is the value upstream settles a pending dialog with when its run
// stops: alert undefined, confirm false, prompt "", form {}. Unlike the
// no-renderer prompt default, a stopped prompt resolves to the empty string.
func StopResult(request Request) any {
	if request.Kind == KindPrompt {
		return ""
	}
	return DefaultResult(request)
}

// Resolve turns a user's answer into the value nct.dialog resolves. Dismissing
// a dialog rejects the script with the upstream message.
func Resolve(request Request, answer Answer) (any, error) {
	if answer.Canceled {
		return nil, errors.New(CancelledMessage)
	}
	switch request.Kind {
	case KindAlert:
		return nil, nil
	case KindConfirm:
		return answer.Confirmed, nil
	case KindPrompt:
		return answer.Text, nil
	case KindForm:
		return Apply(request.Form, answer.Values)
	case KindWaitTimeout:
		if answer.Text == "" {
			return "abort", nil
		}
		return answer.Text, nil
	}
	return nil, errors.New("nct: unknown dialog kind")
}

func fieldDefaultNumber(field Field) (float64, bool) {
	value, ok := field.Default.(float64)
	return value, ok
}

func toNumber(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case bool:
		if number {
			return 1, true
		}
		return 0, true
	case json.Number:
		parsed, err := number.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
		return parsed, err == nil
	}
	return 0, false
}

func aligned(value, base, step float64) bool {
	quotient := (value - base) / step
	return math.Abs(quotient-math.Round(quotient)) < 1e-9
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case float64:
		return typed != 0
	case float32:
		return typed != 0
	case int:
		return typed != 0
	case int64:
		return typed != 0
	}
	return true
}

func equalValues(left, right any) bool {
	// Upstream compares with JavaScript's strict equality, so a number and a
	// numeric string never match.
	return reflect.DeepEqual(left, right)
}
