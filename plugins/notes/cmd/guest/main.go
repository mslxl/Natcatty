//go:build tinygo.wasm

package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"unsafe"

	"github.com/mslxl/natcatty/plugins/notes/engine"
	"github.com/mslxl/natcatty/plugins/notes/protocol"
)

const (
	serviceStorage   uint32 = 1
	storageGet       uint32 = 1
	storageSet       uint32 = 2
	storageDelete    uint32 = 3
	storageList      uint32 = 4
	serviceServices  uint32 = 5
	servicesEmit     uint32 = 13
	serviceUI        uint32 = 6
	uiListen         uint32 = 9
	uiPoll           uint32 = 11
	uiWebviewRespond uint32 = 12
	serviceHosts     uint32 = 7
	hostsList        uint32 = 1
	hostsPick        uint32 = 7
	serviceSessions  uint32 = 8
	sessionsConnect  uint32 = 3
	eventWebview     uint32 = 18
	maxHostBuffer           = 2 << 20
)

var (
	commandScratch [maxHostBuffer]byte
	responseBuffer [maxHostBuffer]byte
	memoryEngine   *engine.Engine
)

//go:wasmimport natcatty_host_v1 now_ns
func hostNowNs() int64

//go:wasmimport natcatty_host_v1 random_get
func hostRandomGet(ptr uint32, length uint32) int32

//go:wasmimport natcatty_host_v1 service_response_len
func hostServiceResponseLen() uint32

//go:wasmimport natcatty_host_v1 service_respond
func hostServiceRespond(requestID uint64, ptr uint32, length uint32) int32

//go:wasmimport natcatty_host_v1 mcp_tool_result
func hostMCPResult(requestID uint32, ptr uint32, length uint32) int32

//go:wasmimport natcatty:svc/storage_v1 call
func rawStorageCall(method uint32, requestPtr uint32, requestLen uint32, responsePtr uint32, responseCap uint32) int32

//go:wasmimport natcatty:svc/services_v1 call
func rawServicesCall(method uint32, requestPtr uint32, requestLen uint32, responsePtr uint32, responseCap uint32) int32

//go:wasmimport natcatty:svc/ui_v1 call
func rawUICall(method uint32, requestPtr uint32, requestLen uint32, responsePtr uint32, responseCap uint32) int32

//go:wasmimport natcatty:svc/hosts_v1 call
func rawHostsCall(method uint32, requestPtr uint32, requestLen uint32, responsePtr uint32, responseCap uint32) int32

//go:wasmimport natcatty:svc/sessions_v1 call
func rawSessionsCall(method uint32, requestPtr uint32, requestLen uint32, responsePtr uint32, responseCap uint32) int32

//export natcatty_abi_version
func natcattyABIVersion() int32 { return 1 }

//export natcatty_init
func natcattyInit() int32 {
	opened, err := engine.Open(&hostKV{}, &hostRuntime{})
	if err != nil {
		return -1
	}
	memoryEngine = opened
	if err := listenWebview(); err != nil {
		return -1
	}
	return 0
}

//export natcatty_scratch
func natcattyScratch() uint32 {
	return pointer(&commandScratch[0])
}

//export natcatty_dispatch
func natcattyDispatch(commandPtr uint32, commandLen uint32) int32 {
	command := guestBytes(commandPtr, commandLen)
	var request struct {
		Kind      string          `json:"kind"`
		RequestID uint32          `json:"requestId"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(command, &request) != nil || request.Kind != "mcp_tool_call" || request.RequestID == 0 {
		return 0
	}
	before := memoryEngine.Sequence()
	response := protocol.MCP(memoryEngine, request.Tool, request.Arguments)
	emitChanges(before)
	ptr, length := guestSlice(response)
	if hostMCPResult(request.RequestID, ptr, length) < 0 {
		return -1
	}
	return 0
}

//export natcatty_service_request
func natcattyServiceRequest(requestID uint64, requestPtr uint32, requestLen uint32) int32 {
	before := memoryEngine.Sequence()
	response := protocol.Service(memoryEngine, guestBytes(requestPtr, requestLen))
	emitChanges(before)
	ptr, length := guestSlice(response)
	if hostServiceRespond(requestID, ptr, length) < 0 {
		return -1
	}
	return 0
}

//export natcatty_poll
func natcattyPoll() int32 {
	pollWebview()
	return 0
}

//export natcatty_shutdown
func natcattyShutdown() int32 { return 0 }

func main() {}

type hostRuntime struct{}

func (*hostRuntime) Now() int64 { return hostNowNs() }

func (*hostRuntime) Random(destination []byte) error {
	if len(destination) == 0 {
		return nil
	}
	ptr, length := guestSlice(destination)
	if hostRandomGet(ptr, length) != 0 {
		return errors.New("host random source failed")
	}
	return nil
}

type hostKV struct{}

type hostEnvelope struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (*hostKV) Get(key string) ([]byte, bool, error) {
	request, _ := json.Marshal(map[string]any{"key": key})
	response, status := callService(serviceStorage, storageGet, request)
	if status != 0 {
		return nil, false, engine.ErrKVTooLarge
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return nil, false, errors.New("storage response is malformed")
	}
	if envelope.Code == "not-found" {
		return nil, false, nil
	}
	if envelope.Code != "ok" {
		return nil, false, storageError(envelope)
	}
	var data struct {
		Value string `json:"value"`
	}
	if json.Unmarshal(envelope.Data, &data) != nil {
		return nil, false, errors.New("storage value is malformed")
	}
	value, err := base64.StdEncoding.DecodeString(data.Value)
	if err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (*hostKV) Set(key string, value []byte) error {
	request, _ := json.Marshal(map[string]any{
		"key": key, "value": base64.StdEncoding.EncodeToString(value),
	})
	response, status := callService(serviceStorage, storageSet, request)
	if status != 0 {
		return engine.ErrKVQuota
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return errors.New("storage response is malformed")
	}
	if envelope.Code == "limit" {
		return engine.ErrKVQuota
	}
	if envelope.Code != "ok" {
		return storageError(envelope)
	}
	return nil
}

func (*hostKV) Delete(key string) error {
	request, _ := json.Marshal(map[string]any{"key": key})
	response, status := callService(serviceStorage, storageDelete, request)
	if status != 0 {
		return errors.New("storage delete transport failed")
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return errors.New("storage response is malformed")
	}
	if envelope.Code == "not-found" {
		return engine.ErrKVNotFound
	}
	if envelope.Code != "ok" {
		return storageError(envelope)
	}
	return nil
}

func (*hostKV) List(prefix string) ([]string, error) {
	request, _ := json.Marshal(map[string]any{"prefix": prefix})
	response, status := callService(serviceStorage, storageList, request)
	if status != 0 {
		return nil, engine.ErrKVTooLarge
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return nil, errors.New("storage response is malformed")
	}
	if envelope.Code == "limit" {
		return nil, engine.ErrKVTooLarge
	}
	if envelope.Code != "ok" {
		return nil, storageError(envelope)
	}
	var data struct {
		Keys []string `json:"keys"`
	}
	if json.Unmarshal(envelope.Data, &data) != nil {
		return nil, errors.New("storage key list is malformed")
	}
	return data.Keys, nil
}

func storageError(envelope hostEnvelope) error {
	switch envelope.Code {
	case "limit":
		return engine.ErrKVQuota
	case "not-found":
		return engine.ErrKVNotFound
	default:
		return errors.New(envelope.Message)
	}
}

func callService(service uint32, method uint32, request []byte) ([]byte, int32) {
	requestPtr, requestLen := guestSlice(request)
	responsePtr := pointer(&responseBuffer[0])
	status := invokeService(service, method, requestPtr, requestLen, responsePtr, uint32(len(responseBuffer)))
	if status != 0 {
		return nil, status
	}
	length := hostServiceResponseLen()
	if length > uint32(len(responseBuffer)) {
		return nil, -2
	}
	return append([]byte(nil), responseBuffer[:length]...), 0
}

func emitChanges(after int64) {
	cursor := after
	for {
		page, err := memoryEngine.Changes(cursor)
		if err != nil || page.Sequence <= cursor {
			return
		}
		for _, change := range page.Changes {
			emitChange(change)
		}
		cursor = page.Sequence
	}
}

func emitChange(change engine.Change) {
	event := ""
	payload := map[string]any{"revision": change.Revision, "change": change.Change}
	switch change.Kind {
	case "note":
		event = "note_changed"
		payload["noteId"] = change.ID
		title, groupID, updatedAt := change.Title, change.GroupID, change.UpdatedAt
		if title == "" || updatedAt == "" {
			if summary, _, _, err := memoryEngine.GetNote(change.ID); err == nil {
				if title == "" {
					title = summary.Title
				}
				if change.GroupID == "" {
					groupID = summary.GroupID
				}
				if updatedAt == "" {
					updatedAt = summary.UpdatedAt
				}
			}
		}
		payload["title"] = title
		payload["groupId"] = groupID
		payload["updatedAt"] = updatedAt
	case "group":
		event = "group_changed"
		payload["groupId"] = change.ID
		parentID, name, groupPath, updatedAt := change.ParentID, change.Name, change.Path, change.UpdatedAt
		if name == "" || groupPath == "" || updatedAt == "" {
			if group, err := memoryEngine.GetGroup(change.ID); err == nil {
				if change.ParentID == "" {
					parentID = group.ParentID
				}
				if name == "" {
					name = group.Name
				}
				if groupPath == "" {
					groupPath = group.Path
				}
				if updatedAt == "" {
					updatedAt = group.UpdatedAt
				}
			}
		}
		payload["parentId"] = parentID
		payload["name"] = name
		payload["path"] = groupPath
		payload["updatedAt"] = updatedAt
	default:
		return
	}
	request, _ := json.Marshal(map[string]any{
		"service": "plugin.natcatty.notes.api",
		"event":   event,
		"payload": payload,
	})
	_, _ = callService(serviceServices, servicesEmit, request)
}

func invokeService(service uint32, method, requestPtr, requestLen, responsePtr, responseCap uint32) int32 {
	switch service {
	case serviceStorage:
		return rawStorageCall(method, requestPtr, requestLen, responsePtr, responseCap)
	case serviceServices:
		return rawServicesCall(method, requestPtr, requestLen, responsePtr, responseCap)
	case serviceHosts:
		return rawHostsCall(method, requestPtr, requestLen, responsePtr, responseCap)
	case serviceSessions:
		return rawSessionsCall(method, requestPtr, requestLen, responsePtr, responseCap)
	default:
		return -1
	}
}

type hostWorkspaceBridge struct{}

func (*hostWorkspaceBridge) ListHosts() ([]protocol.HostSummary, error) {
	response, status := callService(serviceHosts, hostsList, []byte("{}"))
	if status != 0 {
		return nil, &engine.Error{Kind: engine.KindUnavailable, Message: "Host service is unavailable"}
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return nil, &engine.Error{Kind: engine.KindInternal, Message: "Host response is malformed"}
	}
	if envelope.Code == "denied" || envelope.Code == "consent-required" {
		return []protocol.HostSummary{}, nil
	}
	if envelope.Code != "ok" {
		return nil, hostServiceError(envelope)
	}
	var data struct {
		Hosts []protocol.HostSummary `json:"hosts"`
	}
	if json.Unmarshal(envelope.Data, &data) != nil {
		return nil, &engine.Error{Kind: engine.KindInternal, Message: "Host list payload is malformed"}
	}
	return data.Hosts, nil
}

func (*hostWorkspaceBridge) PickHost() (protocol.HostSummary, error) {
	response, status := callService(serviceHosts, hostsPick, []byte("{}"))
	if status != 0 {
		return protocol.HostSummary{}, &engine.Error{Kind: engine.KindUnavailable, Message: "Host picker is unavailable"}
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return protocol.HostSummary{}, &engine.Error{Kind: engine.KindInternal, Message: "Host picker response is malformed"}
	}
	if envelope.Code != "ok" {
		return protocol.HostSummary{}, hostServiceError(envelope)
	}
	var data struct {
		Host protocol.HostSummary `json:"host"`
	}
	if json.Unmarshal(envelope.Data, &data) != nil || data.Host.ID == "" {
		return protocol.HostSummary{}, &engine.Error{Kind: engine.KindInternal, Message: "Host picker returned no Host"}
	}
	return data.Host, nil
}

func (*hostWorkspaceBridge) ConnectHost(hostID string) (protocol.SessionInfo, error) {
	request, _ := json.Marshal(map[string]string{"hostId": hostID})
	response, status := callService(serviceSessions, sessionsConnect, request)
	if status != 0 {
		return protocol.SessionInfo{}, &engine.Error{Kind: engine.KindUnavailable, Message: "Session service is unavailable"}
	}
	var envelope hostEnvelope
	if json.Unmarshal(response, &envelope) != nil {
		return protocol.SessionInfo{}, &engine.Error{Kind: engine.KindInternal, Message: "Session response is malformed"}
	}
	if envelope.Code != "ok" {
		return protocol.SessionInfo{}, hostServiceError(envelope)
	}
	var data struct {
		Session protocol.SessionInfo `json:"session"`
	}
	if json.Unmarshal(envelope.Data, &data) != nil {
		return protocol.SessionInfo{}, &engine.Error{Kind: engine.KindInternal, Message: "Session payload is malformed"}
	}
	return data.Session, nil
}

func hostServiceError(envelope hostEnvelope) error {
	msg := envelope.Message
	if msg == "" {
		msg = "Host operation failed"
	}
	switch envelope.Code {
	case "denied", "consent-required":
		return &engine.Error{Kind: engine.KindDenied, Message: msg}
	case "cancelled":
		return &engine.Error{Kind: engine.KindCancelled, Message: msg}
	case "not-found":
		return &engine.Error{Kind: engine.KindNotFound, Message: msg}
	case "invalid":
		return &engine.Error{Kind: engine.KindBadRequest, Message: msg}
	default:
		return &engine.Error{Kind: engine.KindUnavailable, Message: msg}
	}
}

func listenWebview() error {
	request := make([]byte, 12)
	binary.LittleEndian.PutUint64(request[0:8], 0)
	binary.LittleEndian.PutUint32(request[8:12], eventWebview)
	response, err := callUI(uiListen, request)
	if err != nil {
		return err
	}
	if len(response) < 4 || binary.LittleEndian.Uint32(response[:4]) != 0 {
		return errors.New("webview event subscription was denied")
	}
	return nil
}

func pollWebview() {
	request := []byte{0, 0, 0, 0}
	response, err := callUI(uiPoll, request)
	if err != nil || len(response) < 12 || binary.LittleEndian.Uint32(response[:4]) != 0 {
		return
	}
	messageLen := int(binary.LittleEndian.Uint32(response[4:8]))
	cursor := 8 + messageLen
	if cursor+4 > len(response) {
		return
	}
	count := int(binary.LittleEndian.Uint32(response[cursor : cursor+4]))
	cursor += 4
	for index := 0; index < count; index++ {
		if cursor+76 > len(response) {
			return
		}
		kind := binary.LittleEndian.Uint32(response[cursor : cursor+4])
		textLen := int(binary.LittleEndian.Uint32(response[cursor+72 : cursor+76]))
		end := cursor + 76 + textLen
		if end > len(response) {
			return
		}
		if kind == eventWebview {
			handle := binary.LittleEndian.Uint64(response[cursor+64 : cursor+72])
			answerWebview(response[cursor+76:end], handle)
		}
		cursor = end
	}
}

func answerWebview(text []byte, handle uint64) {
	var event struct {
		Type    string `json:"type"`
		Request uint64 `json:"request"`
		Method  string `json:"method"`
		Payload string `json:"payload"`
	}
	if json.Unmarshal(text, &event) != nil || event.Type != "request" || event.Request == 0 {
		return
	}
	before := memoryEngine.Sequence()
	response := protocol.BridgeWithHost(memoryEngine, &hostWorkspaceBridge{}, event.Method, []byte(event.Payload))
	emitChanges(before)
	reply := make([]byte, 24+len(response))
	binary.LittleEndian.PutUint64(reply[0:8], handle)
	binary.LittleEndian.PutUint64(reply[8:16], event.Request)
	binary.LittleEndian.PutUint32(reply[16:20], 0)
	offset := putString(reply, 20, response)
	_, _ = callUI(uiWebviewRespond, reply[:offset])
}

func callUI(method uint32, request []byte) ([]byte, error) {
	requestPtr, requestLen := guestSlice(request)
	responsePtr := pointer(&responseBuffer[0])
	if rawUICall(method, requestPtr, requestLen, responsePtr, uint32(len(responseBuffer))) != 0 {
		return nil, errors.New("UI call failed")
	}
	length := hostServiceResponseLen()
	if length > uint32(len(responseBuffer)) {
		return nil, errors.New("UI response exceeds the buffer")
	}
	return append([]byte(nil), responseBuffer[:length]...), nil
}

func putString(buffer []byte, offset int, value []byte) int {
	binary.LittleEndian.PutUint32(buffer[offset:offset+4], uint32(len(value)))
	offset += 4
	copy(buffer[offset:], value)
	return offset + len(value)
}

func guestBytes(ptr uint32, length uint32) []byte {
	if length == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(uintptr(ptr))), length)
}

func guestSlice(value []byte) (uint32, uint32) {
	if len(value) == 0 {
		return 0, 0
	}
	return pointer(&value[0]), uint32(len(value))
}

func pointer(value *byte) uint32 {
	return uint32(uintptr(unsafe.Pointer(value)))
}
