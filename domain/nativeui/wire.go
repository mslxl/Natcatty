package nativeui

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// The native UI wire format is little-endian and length-prefixed. Strings are
// UTF-8 with a u32 byte length. Every decoder copies the strings it reads, so
// the caller's buffer may be reused as soon as the call returns.

// Status is the result of one native UI service call. Permission denials and
// validation failures travel here rather than through the transport status,
// because the payload is binary and must stay self-describing.
type Status uint32

const (
	StatusOK          Status = 0
	StatusInvalid     Status = 1
	StatusLimit       Status = 2
	StatusDenied      Status = 3
	StatusStaleHandle Status = 4
	StatusUnavailable Status = 5
	StatusClosed      Status = 6
)

// String renders a status for diagnostics.
func (s Status) String() string {
	switch s {
	case StatusOK:
		return "ok"
	case StatusInvalid:
		return "invalid"
	case StatusLimit:
		return "limit"
	case StatusDenied:
		return "denied"
	case StatusStaleHandle:
		return "stale-handle"
	case StatusUnavailable:
		return "unavailable"
	case StatusClosed:
		return "closed"
	}
	return fmt.Sprintf("status(%d)", uint32(s))
}

// StatusResponse is the response envelope shared by every native UI method.
// Created carries the handles issued by a successful apply.
type StatusResponse struct {
	Status   Status
	Revision uint64
	Message  string
	Created  []Created
}

// EncodeStatus encodes one response envelope.
func EncodeStatus(response StatusResponse) []byte {
	return appendStatus(nil, response)
}

// appendStatus appends one response envelope. Every method that returns a
// status envelope shares this encoding, so a method that appends its own
// fields after the envelope keeps the 1.19 prefix byte for byte.
func appendStatus(out []byte, response StatusResponse) []byte {
	out = appendU32(out, uint32(response.Status))
	out = appendU64(out, response.Revision)
	out = appendString(out, response.Message)
	out = appendU32(out, uint32(len(response.Created)))
	for _, created := range response.Created {
		out = appendU32(out, uint32(created.ID))
		out = appendU64(out, created.Handle)
	}
	return out
}

// DecodeStatus decodes a response envelope.
func DecodeStatus(data []byte) (StatusResponse, error) {
	reader := &wireReader{data: data}
	response, err := decodeStatusFrom(reader)
	if err != nil {
		return response, err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in response")
	}
	return response, nil
}

// decodeStatusFrom decodes the status envelope at the reader's position and
// leaves the reader on the first byte after it. A method whose response
// appends fields after the envelope decodes the same prefix this way.
func decodeStatusFrom(reader *wireReader) (StatusResponse, error) {
	var response StatusResponse
	response.Status = Status(reader.u32())
	response.Revision = reader.u64()
	response.Message = reader.str()
	count := reader.u32()
	if reader.err != nil {
		return response, reader.err
	}
	if count > MaxNodes {
		return response, fmt.Errorf("native ui: %d created nodes exceed the limit", count)
	}
	for i := uint32(0); i < count; i++ {
		created := Created{ID: NodeID(reader.u32()), Handle: reader.u64()}
		if reader.err != nil {
			return response, reader.err
		}
		response.Created = append(response.Created, created)
	}
	return response, nil
}

// BatchErrorStatus maps a batch failure to its wire status.
func BatchErrorStatus(err error) Status {
	var stale *StaleHandleError
	if errors.As(err, &stale) {
		return StatusStaleHandle
	}
	return StatusInvalid
}

// EncodeBatch encodes one apply request.
func EncodeBatch(batch Batch) []byte {
	out := make([]byte, 0, 12+len(batch.Ops)*16)
	out = appendU64(out, uint64(batch.Root))
	out = appendU32(out, uint32(len(batch.Ops)))
	for _, op := range batch.Ops {
		out = append(out, byte(op.Kind))
		switch op.Kind {
		case OpCreate:
			out = appendU32(out, uint32(op.ID))
			out = appendU32(out, uint32(op.NodeKind))
		case OpDestroy:
			out = appendU64(out, uint64(op.Node))
		case OpInsert:
			out = appendU64(out, uint64(op.Parent))
			out = appendU32(out, op.Index)
			out = appendU64(out, uint64(op.Child))
		case OpMove:
			out = appendU64(out, uint64(op.Node))
			out = appendU64(out, uint64(op.Parent))
			out = appendU32(out, op.Index)
		case OpSetProp:
			out = appendU64(out, uint64(op.Node))
			out = appendU32(out, uint32(op.Prop))
			out = appendU32(out, uint32(op.Value.Kind))
			out = appendU64(out, uint64(op.Value.Int))
			out = appendU64(out, math.Float64bits(op.Value.Float))
			out = appendU64(out, uint64(op.Value.Ref))
			out = appendString(out, op.Value.Text)
		case OpSetText:
			out = appendU64(out, uint64(op.Node))
			out = appendString(out, op.Text)
		case OpSetChildren:
			out = appendU64(out, uint64(op.Node))
			out = appendU32(out, uint32(len(op.Children)))
			for _, child := range op.Children {
				out = appendU64(out, uint64(child))
			}
		}
	}
	return out
}

// DecodeBatch decodes one apply request. The byte and op caps apply before
// any operation is built.
func DecodeBatch(data []byte) (Batch, error) {
	if len(data) > MaxBatchBytes {
		return Batch{}, fmt.Errorf("native ui: batch is %d bytes, above %d", len(data), MaxBatchBytes)
	}
	reader := &wireReader{data: data}
	batch := Batch{Root: NodeRef(reader.u64())}
	count := reader.u32()
	if reader.err != nil {
		return batch, reader.err
	}
	if count > MaxBatchOps {
		return batch, fmt.Errorf("native ui: batch has %d ops, above %d", count, MaxBatchOps)
	}
	batch.Ops = make([]Op, 0, count)
	for i := uint32(0); i < count; i++ {
		kind := OpKind(reader.u8())
		op := Op{Kind: kind}
		switch kind {
		case OpCreate:
			op.ID = NodeID(reader.u32())
			op.NodeKind = NodeKind(reader.u32())
		case OpDestroy:
			op.Node = NodeRef(reader.u64())
		case OpInsert:
			op.Parent = NodeRef(reader.u64())
			op.Index = reader.u32()
			op.Child = NodeRef(reader.u64())
		case OpMove:
			op.Node = NodeRef(reader.u64())
			op.Parent = NodeRef(reader.u64())
			op.Index = reader.u32()
		case OpSetProp:
			op.Node = NodeRef(reader.u64())
			op.Prop = PropID(reader.u32())
			op.Value.Kind = PropValueKind(reader.u32())
			op.Value.Int = int64(reader.u64())
			op.Value.Float = math.Float64frombits(reader.u64())
			op.Value.Ref = NodeRef(reader.u64())
			op.Value.Text = reader.str()
		case OpSetText:
			op.Node = NodeRef(reader.u64())
			op.Text = reader.str()
		case OpSetChildren:
			op.Node = NodeRef(reader.u64())
			children := reader.u32()
			if reader.err != nil {
				break
			}
			if children > MaxNodes {
				return batch, fmt.Errorf("native ui: %d children exceed the node limit", children)
			}
			op.Children = make([]NodeRef, 0, children)
			for j := uint32(0); j < children; j++ {
				op.Children = append(op.Children, NodeRef(reader.u64()))
			}
		default:
			return batch, fmt.Errorf("native ui: unknown op kind %d", kind)
		}
		if reader.err != nil {
			return batch, reader.err
		}
		batch.Ops = append(batch.Ops, op)
	}
	if reader.remaining() != 0 {
		return batch, errors.New("native ui: trailing bytes in batch")
	}
	return batch, nil
}

// EventFrameSize is the fixed part of one encoded event.
const EventFrameSize = 76

// Encoded event sizes used to bound one ui.poll response.
const (
	// PollResponseEnvelopeBytes is the encoded size of an ok poll response
	// with an empty message and no events: status u32, message string, and
	// event count u32.
	PollResponseEnvelopeBytes = 12
	// PollResponseBudgetBytes is the ordinary encoded byte budget for one
	// ui.poll response. The host drains only the oldest events that fit and
	// leaves the rest queued in order for a later poll, so a guest with the
	// advertised 256 KiB response buffer never loses an event to the buffer
	// limit. This leaves ample headroom below that buffer.
	PollResponseBudgetBytes = 128 << 10
	// MaxPollResponseBytes is the largest encoded ui.poll response the host
	// returns. A single event larger than PollResponseBudgetBytes is returned
	// alone when its response fits this cap. When it does not, poll returns
	// StatusLimit without draining the queue, so the event is never lost and
	// the guest sees a typed limit instead of a transport failure.
	MaxPollResponseBytes = 256 << 10
)

// EventWireSize returns the number of bytes EncodeEvents writes for ev.
func EventWireSize(ev Event) int { return EventFrameSize + 4 + len(ev.Text) }

// PollResponseWireSize returns the encoded size of one ok poll response with
// an empty message and the given events.
func PollResponseWireSize(events []Event) int {
	size := PollResponseEnvelopeBytes
	for _, ev := range events {
		size += EventWireSize(ev)
	}
	return size
}

// EncodeEvents encodes queued events for a poll response.
func EncodeEvents(events []Event) []byte {
	out := make([]byte, 0, len(events)*(EventFrameSize+16))
	for _, ev := range events {
		out = appendU32(out, uint32(ev.Kind))
		out = appendU32(out, 0)
		out = appendU64(out, uint64(ev.Node))
		out = appendU64(out, uint64(ev.Time))
		out = appendU32(out, uint32(ev.Key))
		out = appendU32(out, uint32(ev.Mods))
		out = appendU32(out, uint32(ev.Button))
		out = appendU32(out, uint32(ev.Index))
		out = appendF32(out, ev.X)
		out = appendF32(out, ev.Y)
		out = appendF32(out, ev.DX)
		out = appendF32(out, ev.DY)
		out = appendF32(out, ev.Width)
		out = appendF32(out, ev.Height)
		out = appendU64(out, uint64(ev.Related))
		out = appendString(out, ev.Text)
	}
	return out
}

// DecodeEvents decodes a poll payload.
func DecodeEvents(data []byte) ([]Event, error) {
	reader := &wireReader{data: data}
	var events []Event
	for reader.remaining() > 0 {
		event, err := decodeEventFrame(reader)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func decodeEventFrame(reader *wireReader) (Event, error) {
	if reader.remaining() < EventFrameSize {
		return Event{}, errors.New("native ui: truncated event")
	}
	event := Event{
		Kind: EventKind(reader.u32()),
	}
	reader.u32() // reserved field keeps the frame aligned
	event.Node = NodeRef(reader.u64())
	event.Time = int64(reader.u64())
	event.Key = Key(reader.u32())
	event.Mods = Modifiers(reader.u32())
	event.Button = int32(reader.u32())
	event.Index = int32(reader.u32())
	event.X = reader.f32()
	event.Y = reader.f32()
	event.DX = reader.f32()
	event.DY = reader.f32()
	event.Width = reader.f32()
	event.Height = reader.f32()
	event.Related = NodeRef(reader.u64())
	event.Text = reader.str()
	if reader.err != nil {
		return Event{}, reader.err
	}
	if !event.Kind.Valid() {
		return Event{}, fmt.Errorf("native ui: unknown event kind %d", event.Kind)
	}
	return event, nil
}

// ListenRequest asks the host to queue one event kind for one node.
type ListenRequest struct {
	Node  NodeRef
	Event EventKind
}

// DecodeListenRequest decodes a listen request.
func DecodeListenRequest(data []byte) (ListenRequest, error) {
	reader := &wireReader{data: data}
	request := ListenRequest{Node: NodeRef(reader.u64()), Event: EventKind(reader.u32())}
	if reader.err != nil {
		return request, reader.err
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in listen request")
	}
	if !request.Event.Valid() {
		return request, fmt.Errorf("native ui: unknown event kind %d", request.Event)
	}
	return request, nil
}

// EncodeListenRequest encodes a listen request.
func EncodeListenRequest(request ListenRequest) []byte {
	return appendU32(appendU64(nil, uint64(request.Node)), uint32(request.Event))
}

// MaxPollEvents caps one poll request. Zero asks for everything queued, which
// is already bounded by MaxQueuedEvents.
const MaxPollEvents = MaxQueuedEvents

// EncodeUnlistenRequest encodes one listener handle.
func EncodeUnlistenRequest(listener uint64) []byte {
	return appendU64(nil, listener)
}

// DecodeUnlistenRequest decodes one listener handle.
func DecodeUnlistenRequest(data []byte) (uint64, error) {
	if len(data) != 8 {
		return 0, errors.New("native ui: unlisten request must be one u64")
	}
	return binary.LittleEndian.Uint64(data), nil
}

// EncodePollRequest encodes the maximum number of events to drain, or zero for
// everything queued.
func EncodePollRequest(max uint32) []byte {
	return appendU32(nil, max)
}

// DecodePollRequest decodes a poll request.
func DecodePollRequest(data []byte) (int, error) {
	if len(data) != 4 {
		return 0, errors.New("native ui: poll request must be one u32")
	}
	max := binary.LittleEndian.Uint32(data)
	if max > MaxPollEvents {
		return 0, fmt.Errorf("native ui: poll of %d events exceeds the limit of %d", max, MaxPollEvents)
	}
	return int(max), nil
}

// PollResponse carries queued events. The host never calls the guest
// synchronously; the guest drains this response from inside its poll export.
type PollResponse struct {
	Status  Status
	Message string
	Events  []Event
}

// EncodePollResponse encodes one poll response.
func EncodePollResponse(response PollResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendString(out, response.Message)
	out = appendU32(out, uint32(len(response.Events)))
	return append(out, EncodeEvents(response.Events)...)
}

// DecodePollResponse decodes one poll response and validates the declared
// event count against the frames that follow.
func DecodePollResponse(data []byte) (PollResponse, error) {
	reader := &wireReader{data: data}
	response := PollResponse{Status: Status(reader.u32()), Message: reader.str()}
	count := reader.u32()
	if reader.err != nil {
		return response, reader.err
	}
	if count > MaxQueuedEvents {
		return response, fmt.Errorf("native ui: poll response carries %d events, above %d", count, MaxQueuedEvents)
	}
	for i := uint32(0); i < count; i++ {
		event, err := decodeEventFrame(reader)
		if err != nil {
			return response, err
		}
		response.Events = append(response.Events, event)
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in poll response")
	}
	return response, nil
}

// ListenResponse carries the new listener handle.
type ListenResponse struct {
	Status   Status
	Listener uint64
	Message  string
}

// EncodeListenResponse encodes a listen response.
func EncodeListenResponse(response ListenResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendU64(out, response.Listener)
	return appendString(out, response.Message)
}

// DecodeListenResponse decodes a listen response.
func DecodeListenResponse(data []byte) (ListenResponse, error) {
	reader := &wireReader{data: data}
	response := ListenResponse{Status: Status(reader.u32()), Listener: reader.u64()}
	response.Message = reader.str()
	if reader.err != nil {
		return response, reader.err
	}
	return response, nil
}

// ViewOpenRequest is one open_view or restore request. The guest names a
// registered view, a placement, an open mode, and an optional View target; it
// never supplies an instance policy or Host id.
type ViewOpenRequest struct {
	ViewID      string
	ContextKey  string
	Placement   string
	Mode        string
	TargetTabID string
	TargetSide  string
	InstanceID  string
	State       []byte
}

// MaxViewStateBytes bounds per-instance restore state on the wire.
const MaxViewStateBytes = 64 << 10

// ErrViewStateTooLarge marks restore state above MaxViewStateBytes. Callers
// map it to the protocol's limit status, not a malformed-request status.
var ErrViewStateTooLarge = errors.New("native ui: view state exceeds the per-instance limit")

// EncodeViewOpenRequest encodes one open_view or restore request.
func EncodeViewOpenRequest(request ViewOpenRequest) []byte {
	out := appendString(nil, request.ViewID)
	out = appendString(out, request.ContextKey)
	out = appendString(out, request.Placement)
	out = appendString(out, request.Mode)
	out = appendString(out, request.TargetTabID)
	out = appendString(out, request.TargetSide)
	out = appendString(out, request.InstanceID)
	out = appendU32(out, uint32(len(request.State)))
	return append(out, request.State...)
}

// DecodeViewOpenRequest decodes one open_view or restore request.
func DecodeViewOpenRequest(data []byte) (ViewOpenRequest, error) {
	reader := &wireReader{data: data}
	request := ViewOpenRequest{
		ViewID:      reader.str(),
		ContextKey:  reader.str(),
		Placement:   reader.str(),
		Mode:        reader.str(),
		TargetTabID: reader.str(),
		TargetSide:  reader.str(),
		InstanceID:  reader.str(),
	}
	size := reader.u32()
	if reader.err != nil {
		return request, reader.err
	}
	if size > MaxViewStateBytes {
		return request, fmt.Errorf("%w: %d bytes exceeds %d",
			ErrViewStateTooLarge, size, MaxViewStateBytes)
	}
	if !reader.need(int(size)) {
		return request, reader.err
	}
	request.State = append([]byte(nil), reader.data[reader.pos:reader.pos+int(size)]...)
	reader.pos += int(size)
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in view open request")
	}
	return request, nil
}

// UIViewStateResponse is the response to ui.state_read: the shared status
// envelope followed by the instance's opaque restore state.
type UIViewStateResponse struct {
	StatusResponse
	State []byte
}

// EncodeUIViewStateResponse encodes one ui.state_read response.
func EncodeUIViewStateResponse(response UIViewStateResponse) []byte {
	out := appendStatus(nil, response.StatusResponse)
	out = appendU32(out, uint32(len(response.State)))
	return append(out, response.State...)
}

// DecodeUIViewStateResponse decodes one ui.state_read response.
func DecodeUIViewStateResponse(data []byte) (UIViewStateResponse, error) {
	reader := &wireReader{data: data}
	envelope, err := decodeStatusFrom(reader)
	if err != nil {
		return UIViewStateResponse{}, err
	}
	response := UIViewStateResponse{StatusResponse: envelope}
	size := reader.u32()
	if reader.err != nil {
		return response, reader.err
	}
	if size > MaxViewStateBytes {
		return response, fmt.Errorf("native ui: view state of %d bytes exceeds %d", size, MaxViewStateBytes)
	}
	if !reader.need(int(size)) {
		return response, reader.err
	}
	response.State = append([]byte(nil), reader.data[reader.pos:reader.pos+int(size)]...)
	reader.pos += int(size)
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in view state response")
	}
	return response, nil
}

// EncodeUIViewStateWriteRequest encodes one ui.state_write request.
func EncodeUIViewStateWriteRequest(state []byte) []byte {
	out := appendU32(nil, uint32(len(state)))
	return append(out, state...)
}

// DecodeUIViewStateWriteRequest decodes one ui.state_write request: a u32 byte
// length followed by the opaque state. The state shares the same 64 KiB bound
// as open_view and restore.
func DecodeUIViewStateWriteRequest(data []byte) ([]byte, error) {
	reader := &wireReader{data: data}
	size := reader.u32()
	if reader.err != nil {
		return nil, reader.err
	}
	if size > MaxViewStateBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds %d",
			ErrViewStateTooLarge, size, MaxViewStateBytes)
	}
	if !reader.need(int(size)) {
		return nil, reader.err
	}
	state := append([]byte(nil), reader.data[reader.pos:reader.pos+int(size)]...)
	reader.pos += int(size)
	if reader.remaining() != 0 {
		return nil, errors.New("native ui: trailing bytes in view state write request")
	}
	return state, nil
}

// ViewControlRequest addresses one View Instance handle.
type ViewControlRequest struct {
	Handle string
}

// EncodeViewControlRequest encodes a close, focus, or attach request.
func EncodeViewControlRequest(handle string) []byte {
	return appendString(nil, handle)
}

// DecodeViewControlRequest decodes a close, focus, or attach request.
func DecodeViewControlRequest(data []byte) (ViewControlRequest, error) {
	reader := &wireReader{data: data}
	request := ViewControlRequest{Handle: reader.str()}
	if reader.err != nil {
		return request, reader.err
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in view control request")
	}
	return request, nil
}

// ViewResponse carries the stable instance handle of open_view and restore,
// its message, and then the host-derived context the instance was opened with.
// The context key is a Host id for a host-scoped View; HostLabel is that Host's
// display label and is empty for a global View. The first three fields keep
// their 1.19 positions, so a guest that predates the context fields still reads
// the status, handle, and message.
type ViewResponse struct {
	Status     Status
	Handle     string
	Message    string
	ContextKey string
	HostLabel  string
}

// EncodeViewResponse encodes one open_view or restore response.
func EncodeViewResponse(response ViewResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendString(out, response.Handle)
	out = appendString(out, response.Message)
	out = appendString(out, response.ContextKey)
	return appendString(out, response.HostLabel)
}

// DecodeViewResponse decodes one open_view or restore response.
func DecodeViewResponse(data []byte) (ViewResponse, error) {
	reader := &wireReader{data: data}
	response := ViewResponse{
		Status:  Status(reader.u32()),
		Handle:  reader.str(),
		Message: reader.str(),
	}
	response.ContextKey = reader.str()
	response.HostLabel = reader.str()
	if reader.err != nil {
		return response, reader.err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in view response")
	}
	return response, nil
}

// ViewAttachResponse is the successful attach response. It begins with the
// exact status envelope EncodeStatus produces in 1.19 (status, revision,
// message, created count and entries), then appends the instance handle and
// the host-derived context. The envelope's Revision and Created fields are
// preserved, though an attach never issues created handles. The context key is
// a Host id for a host-scoped View; HostLabel is that Host's display label and
// is empty for a global View.
type ViewAttachResponse struct {
	StatusResponse
	Handle     string
	ContextKey string
	HostLabel  string
}

// EncodeViewAttachResponse encodes one attach response.
func EncodeViewAttachResponse(response ViewAttachResponse) []byte {
	out := appendStatus(nil, response.StatusResponse)
	out = appendString(out, response.Handle)
	out = appendString(out, response.ContextKey)
	return appendString(out, response.HostLabel)
}

// DecodeViewAttachResponse decodes one attach response.
func DecodeViewAttachResponse(data []byte) (ViewAttachResponse, error) {
	reader := &wireReader{data: data}
	envelope, err := decodeStatusFrom(reader)
	if err != nil {
		return ViewAttachResponse{}, err
	}
	response := ViewAttachResponse{StatusResponse: envelope}
	response.Handle = reader.str()
	response.ContextKey = reader.str()
	response.HostLabel = reader.str()
	if reader.err != nil {
		return response, reader.err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in view attach response")
	}
	return response, nil
}

// UIContextKind is the scope of the context recorded for one native UI
// session. The numeric values are part of the wire contract.
type UIContextKind uint32

const (
	// UIContextLocal is the app-wide context. Its Host id and label are empty.
	UIContextLocal UIContextKind = 0
	// UIContextHost is the context of one saved Host. HostID is the stable
	// Host id and HostLabel its display label at the time of the call.
	UIContextHost UIContextKind = 1
)

// String renders a context kind for diagnostics.
func (k UIContextKind) String() string {
	switch k {
	case UIContextLocal:
		return "local"
	case UIContextHost:
		return "host"
	}
	return fmt.Sprintf("kind(%d)", uint32(k))
}

// UIContextResponse is the response to ui.context. It begins with the exact
// status envelope every native UI method shares, then appends the context kind
// and the Host fields, then the stable instance handle. A local context
// carries empty Host fields; a session with no attached View Instance carries
// an empty handle.
type UIContextResponse struct {
	StatusResponse
	Kind      UIContextKind
	HostID    string
	HostLabel string
	Handle    string
}

// EncodeUIContextResponse encodes one ui.context response.
func EncodeUIContextResponse(response UIContextResponse) []byte {
	out := appendStatus(nil, response.StatusResponse)
	out = appendU32(out, uint32(response.Kind))
	out = appendString(out, response.HostID)
	out = appendString(out, response.HostLabel)
	return appendString(out, response.Handle)
}

// DecodeUIContextResponse decodes one ui.context response.
func DecodeUIContextResponse(data []byte) (UIContextResponse, error) {
	reader := &wireReader{data: data}
	envelope, err := decodeStatusFrom(reader)
	if err != nil {
		return UIContextResponse{}, err
	}
	response := UIContextResponse{StatusResponse: envelope}
	response.Kind = UIContextKind(reader.u32())
	response.HostID = reader.str()
	response.HostLabel = reader.str()
	response.Handle = reader.str()
	if reader.err != nil {
		return response, reader.err
	}
	if response.Kind != UIContextLocal && response.Kind != UIContextHost {
		return response, fmt.Errorf("native ui: unknown context kind %d", uint32(response.Kind))
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in ui context response")
	}
	return response, nil
}

// EditorTextRequest is one chunked editor set or append request. Remove is
// zero for an insert or append.
type EditorTextRequest struct {
	Node   NodeRef
	Offset uint32
	Remove uint32
	Text   string
}

// EncodeEditorTextRequest encodes one range set or append request.
func EncodeEditorTextRequest(request EditorTextRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, request.Offset)
	out = appendU32(out, request.Remove)
	return appendString(out, request.Text)
}

// DecodeEditorTextRequest decodes one range set or append request.
func DecodeEditorTextRequest(data []byte) (EditorTextRequest, error) {
	reader := &wireReader{data: data}
	request := EditorTextRequest{
		Node:   NodeRef(reader.u64()),
		Offset: reader.u32(),
		Remove: reader.u32(),
		Text:   reader.str(),
	}
	if reader.err != nil {
		return request, reader.err
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in editor text request")
	}
	if len(request.Text) > EditorChunkBytes {
		return request, fmt.Errorf("native ui: editor chunk of %d bytes exceeds %d",
			len(request.Text), EditorChunkBytes)
	}
	return request, nil
}

// EditorReadRequest asks for one chunk of an editor buffer. A zero Length
// asks for one chunk.
type EditorReadRequest struct {
	Node   NodeRef
	Offset uint32
	Length uint32
}

// EncodeEditorReadRequest encodes one editor range read request.
func EncodeEditorReadRequest(request EditorReadRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, request.Offset)
	return appendU32(out, request.Length)
}

// DecodeEditorReadRequest decodes one editor range read request.
func DecodeEditorReadRequest(data []byte) (EditorReadRequest, error) {
	if len(data) != 16 {
		return EditorReadRequest{}, errors.New("native ui: editor read request must be 16 bytes")
	}
	request := EditorReadRequest{
		Node:   NodeRef(binary.LittleEndian.Uint64(data)),
		Offset: binary.LittleEndian.Uint32(data[8:]),
		Length: binary.LittleEndian.Uint32(data[12:]),
	}
	if request.Length > EditorChunkBytes {
		return request, fmt.Errorf("native ui: editor read of %d bytes exceeds %d",
			request.Length, EditorChunkBytes)
	}
	return request, nil
}

// EditorSpansRequest replaces the plugin-supplied highlighting spans.
type EditorSpansRequest struct {
	Node  NodeRef
	Spans []EditorSpan
}

// EncodeEditorSpansRequest encodes one span replacement request.
func EncodeEditorSpansRequest(request EditorSpansRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, uint32(len(request.Spans)))
	for _, span := range request.Spans {
		out = appendU32(out, span.Start)
		out = appendU32(out, span.Length)
		out = appendU32(out, uint32(span.Token))
	}
	return out
}

// DecodeEditorSpansRequest decodes one span replacement request.
func DecodeEditorSpansRequest(data []byte) (EditorSpansRequest, error) {
	reader := &wireReader{data: data}
	request := EditorSpansRequest{Node: NodeRef(reader.u64())}
	count := reader.u32()
	if reader.err != nil {
		return request, reader.err
	}
	if count > MaxEditorSpans {
		return request, fmt.Errorf("native ui: %d editor spans exceed %d", count, MaxEditorSpans)
	}
	for i := uint32(0); i < count; i++ {
		span := EditorSpan{Start: reader.u32(), Length: reader.u32(), Token: Token(reader.u32())}
		if reader.err != nil {
			return request, reader.err
		}
		request.Spans = append(request.Spans, span)
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in editor spans request")
	}
	return request, nil
}

// EditorDiagnosticsRequest replaces the diagnostics of one editor.
type EditorDiagnosticsRequest struct {
	Node        NodeRef
	Diagnostics []EditorDiagnostic
}

// EncodeEditorDiagnosticsRequest encodes one diagnostics replacement request.
func EncodeEditorDiagnosticsRequest(request EditorDiagnosticsRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, uint32(len(request.Diagnostics)))
	for _, diagnostic := range request.Diagnostics {
		out = appendU32(out, diagnostic.Start)
		out = appendU32(out, diagnostic.Length)
		out = appendU32(out, uint32(diagnostic.Severity))
		out = appendString(out, diagnostic.Message)
	}
	return out
}

// DecodeEditorDiagnosticsRequest decodes one diagnostics request.
func DecodeEditorDiagnosticsRequest(data []byte) (EditorDiagnosticsRequest, error) {
	reader := &wireReader{data: data}
	request := EditorDiagnosticsRequest{Node: NodeRef(reader.u64())}
	count := reader.u32()
	if reader.err != nil {
		return request, reader.err
	}
	if count > MaxEditorDiagnostics {
		return request, fmt.Errorf("native ui: %d editor diagnostics exceed %d",
			count, MaxEditorDiagnostics)
	}
	for i := uint32(0); i < count; i++ {
		diagnostic := EditorDiagnostic{
			Start:    reader.u32(),
			Length:   reader.u32(),
			Severity: DiagnosticSeverity(reader.u32()),
			Message:  reader.str(),
		}
		if reader.err != nil {
			return request, reader.err
		}
		request.Diagnostics = append(request.Diagnostics, diagnostic)
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in editor diagnostics request")
	}
	return request, nil
}

// EditorFoldsRequest replaces the folded line ranges of one editor.
type EditorFoldsRequest struct {
	Node  NodeRef
	Folds []EditorFold
}

// EncodeEditorFoldsRequest encodes one fold replacement request.
func EncodeEditorFoldsRequest(request EditorFoldsRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, uint32(len(request.Folds)))
	for _, fold := range request.Folds {
		out = appendU32(out, fold.StartLine)
		out = appendU32(out, fold.EndLine)
	}
	return out
}

// DecodeEditorFoldsRequest decodes one fold replacement request.
func DecodeEditorFoldsRequest(data []byte) (EditorFoldsRequest, error) {
	reader := &wireReader{data: data}
	request := EditorFoldsRequest{Node: NodeRef(reader.u64())}
	count := reader.u32()
	if reader.err != nil {
		return request, reader.err
	}
	if count > MaxEditorFolds {
		return request, fmt.Errorf("native ui: %d editor folds exceed %d", count, MaxEditorFolds)
	}
	for i := uint32(0); i < count; i++ {
		fold := EditorFold{StartLine: reader.u32(), EndLine: reader.u32()}
		if reader.err != nil {
			return request, reader.err
		}
		request.Folds = append(request.Folds, fold)
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in editor folds request")
	}
	return request, nil
}

// EditorCompletionsRequest replaces the completion suggestions of one editor.
type EditorCompletionsRequest struct {
	Node        NodeRef
	Completions []EditorCompletion
}

// EncodeEditorCompletionsRequest encodes one completion replacement request.
func EncodeEditorCompletionsRequest(request EditorCompletionsRequest) []byte {
	out := appendU64(nil, uint64(request.Node))
	out = appendU32(out, uint32(len(request.Completions)))
	for _, completion := range request.Completions {
		out = appendString(out, completion.Label)
		out = appendString(out, completion.Insert)
		out = appendString(out, completion.Detail)
	}
	return out
}

// DecodeEditorCompletionsRequest decodes one completion request.
func DecodeEditorCompletionsRequest(data []byte) (EditorCompletionsRequest, error) {
	reader := &wireReader{data: data}
	request := EditorCompletionsRequest{Node: NodeRef(reader.u64())}
	count := reader.u32()
	if reader.err != nil {
		return request, reader.err
	}
	if count > MaxEditorCompletions {
		return request, fmt.Errorf("native ui: %d editor completions exceed %d",
			count, MaxEditorCompletions)
	}
	for i := uint32(0); i < count; i++ {
		completion := EditorCompletion{
			Label:  reader.str(),
			Insert: reader.str(),
			Detail: reader.str(),
		}
		if reader.err != nil {
			return request, reader.err
		}
		request.Completions = append(request.Completions, completion)
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in editor completions request")
	}
	return request, nil
}

// EditorTextResponse carries one range of editor text and the total buffer
// size so a guest can page a document larger than one chunk.
type EditorTextResponse struct {
	Status  Status
	Offset  uint32
	Total   uint32
	Text    string
	Message string
}

// EncodeEditorTextResponse encodes one editor text response.
func EncodeEditorTextResponse(response EditorTextResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendU32(out, response.Offset)
	out = appendU32(out, response.Total)
	out = appendString(out, response.Text)
	return appendString(out, response.Message)
}

// DecodeEditorTextResponse decodes one editor text response.
func DecodeEditorTextResponse(data []byte) (EditorTextResponse, error) {
	reader := &wireReader{data: data}
	response := EditorTextResponse{
		Status:  Status(reader.u32()),
		Offset:  reader.u32(),
		Total:   reader.u32(),
		Text:    reader.str(),
		Message: reader.str(),
	}
	if reader.err != nil {
		return response, reader.err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in editor text response")
	}
	return response, nil
}

// EditorDirtyResponse carries the coalesced dirty ranges of one editor.
type EditorDirtyResponse struct {
	Status  Status
	Total   uint32
	Ranges  []ByteRange
	Message string
}

// EncodeEditorDirtyResponse encodes one dirty-range response.
func EncodeEditorDirtyResponse(response EditorDirtyResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendU32(out, response.Total)
	out = appendU32(out, uint32(len(response.Ranges)))
	for _, changed := range response.Ranges {
		out = appendU32(out, changed.Start)
		out = appendU32(out, changed.Length)
	}
	return appendString(out, response.Message)
}

// DecodeEditorDirtyResponse decodes one dirty-range response.
func DecodeEditorDirtyResponse(data []byte) (EditorDirtyResponse, error) {
	reader := &wireReader{data: data}
	response := EditorDirtyResponse{Status: Status(reader.u32()), Total: reader.u32()}
	count := reader.u32()
	if reader.err != nil {
		return response, reader.err
	}
	if count > MaxEditorFindMatches {
		return response, fmt.Errorf("native ui: %d dirty ranges exceed %d", count, MaxEditorFindMatches)
	}
	for i := uint32(0); i < count; i++ {
		response.Ranges = append(response.Ranges, ByteRange{Start: reader.u32(), Length: reader.u32()})
		if reader.err != nil {
			return response, reader.err
		}
	}
	response.Message = reader.str()
	if reader.err != nil {
		return response, reader.err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in editor dirty response")
	}
	return response, nil
}

// FilePickRequest asks the host to show a local or remote file picker. Access
// is "read" or "write". A remote request names the exact Host.
type FilePickRequest struct {
	Access string
	Remote bool
	Host   string
}

// EncodeFilePickRequest encodes one file picker request.
func EncodeFilePickRequest(request FilePickRequest) []byte {
	out := appendString(nil, request.Access)
	if request.Remote {
		out = append(out, 1)
	} else {
		out = append(out, 0)
	}
	return appendString(out, request.Host)
}

// DecodeFilePickRequest decodes one file picker request.
func DecodeFilePickRequest(data []byte) (FilePickRequest, error) {
	reader := &wireReader{data: data}
	request := FilePickRequest{Access: reader.str(), Remote: reader.u8() != 0, Host: reader.str()}
	if reader.err != nil {
		return request, reader.err
	}
	if reader.remaining() != 0 {
		return request, errors.New("native ui: trailing bytes in file pick request")
	}
	if request.Access != "read" && request.Access != "write" {
		return request, fmt.Errorf("native ui: unknown file access %q", request.Access)
	}
	if request.Remote && request.Host == "" {
		return request, errors.New("native ui: a remote file pick needs a host")
	}
	if !request.Remote && request.Host != "" {
		return request, errors.New("native ui: a local file pick has no host")
	}
	return request, nil
}

// FilePickResponse returns the canonical picked path and its access mode. A
// cancelled picker has StatusUnavailable and an empty path.
type FilePickResponse struct {
	Status  Status
	Path    string
	Host    string
	Access  string
	Message string
}

// EncodeFilePickResponse encodes one file picker response.
func EncodeFilePickResponse(response FilePickResponse) []byte {
	out := appendU32(nil, uint32(response.Status))
	out = appendString(out, response.Path)
	out = appendString(out, response.Host)
	out = appendString(out, response.Access)
	return appendString(out, response.Message)
}

// DecodeFilePickResponse decodes one file picker response.
func DecodeFilePickResponse(data []byte) (FilePickResponse, error) {
	reader := &wireReader{data: data}
	response := FilePickResponse{
		Status:  Status(reader.u32()),
		Path:    reader.str(),
		Host:    reader.str(),
		Access:  reader.str(),
		Message: reader.str(),
	}
	if reader.err != nil {
		return response, reader.err
	}
	if reader.remaining() != 0 {
		return response, errors.New("native ui: trailing bytes in file pick response")
	}
	return response, nil
}

// --- primitive helpers ---

func appendU32(out []byte, value uint32) []byte {
	return binary.LittleEndian.AppendUint32(out, value)
}

func appendU64(out []byte, value uint64) []byte {
	return binary.LittleEndian.AppendUint64(out, value)
}

func appendF32(out []byte, value float32) []byte {
	return binary.LittleEndian.AppendUint32(out, math.Float32bits(value))
}

func appendString(out []byte, value string) []byte {
	out = appendU32(out, uint32(len(value)))
	return append(out, value...)
}

type wireReader struct {
	data []byte
	pos  int
	err  error
}

func (r *wireReader) remaining() int { return len(r.data) - r.pos }

func (r *wireReader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if r.pos+n > len(r.data) {
		r.err = errors.New("native ui: truncated payload")
		return false
	}
	return true
}

func (r *wireReader) u8() uint8 {
	if !r.need(1) {
		return 0
	}
	value := r.data[r.pos]
	r.pos++
	return value
}

func (r *wireReader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	value := binary.LittleEndian.Uint32(r.data[r.pos:])
	r.pos += 4
	return value
}

func (r *wireReader) u64() uint64 {
	if !r.need(8) {
		return 0
	}
	value := binary.LittleEndian.Uint64(r.data[r.pos:])
	r.pos += 8
	return value
}

func (r *wireReader) f32() float32 {
	return math.Float32frombits(r.u32())
}

func (r *wireReader) str() string {
	length := int(r.u32())
	if r.err != nil {
		return ""
	}
	if length < 0 || length > MaxTextBytes {
		r.err = fmt.Errorf("native ui: string of %d bytes exceeds %d", length, MaxTextBytes)
		return ""
	}
	if !r.need(length) {
		return ""
	}
	value := string(r.data[r.pos : r.pos+length])
	r.pos += length
	return value
}
