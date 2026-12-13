package plugin

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"

	domainnativeui "github.com/mslxl/natcatty/domain/nativeui"
	domainplugin "github.com/mslxl/natcatty/domain/plugin"
	domainpluginabi "github.com/mslxl/natcatty/domain/plugin/abi"
)

// uiCall executes one native UI service call. Unlike the baseline services,
// the payload is the binary retained-tree encoding generated from the IDL:
// permission denials and validation failures travel in the binary status
// envelope, never in the JSON transport envelope.
func (d serviceDispatcher) uiCall(ctx context.Context, call ServiceCall) (response []byte) {
	defer func() {
		if recovered := recover(); recovered != nil {
			response = domainnativeui.EncodeStatus(domainnativeui.StatusResponse{
				Status:  domainnativeui.StatusUnavailable,
				Message: fmt.Sprintf("native ui host failure: %v", recovered),
			})
		}
	}()
	if d.session == nil {
		return uiStatus(domainnativeui.StatusUnavailable, ErrServiceUnavailable.Error())
	}
	ui := d.session.NativeUI()
	if ui == nil {
		return uiStatus(domainnativeui.StatusUnavailable, "native ui is not configured")
	}
	method, ok := uiMethodName(call.Method)
	if !ok {
		return uiStatus(domainnativeui.StatusInvalid,
			fmt.Sprintf("unknown method %d for service %q", call.Method, call.Service))
	}
	if call.Method == domainpluginabi.UiMethodWebviewRespond {
		return d.webviewRespond(call)
	}
	if !uiNativeMethod(call.Method) {
		return uiStatus(domainnativeui.StatusUnavailable,
			fmt.Sprintf("ui.%s is not served by this host", method))
	}

	switch call.Method {
	case domainpluginabi.UiMethodApply:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		batch, err := domainnativeui.DecodeBatch(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		result, err := ui.Apply(batch)
		if err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return domainnativeui.EncodeStatus(domainnativeui.StatusResponse{
			Status:   domainnativeui.StatusOK,
			Revision: result.Revision,
			Created:  result.Created,
		})
	case domainpluginabi.UiMethodListen:
		request, err := domainnativeui.DecodeListenRequest(call.Request)
		if err != nil {
			return domainnativeui.EncodeListenResponse(domainnativeui.ListenResponse{
				Status: domainnativeui.StatusInvalid, Message: err.Error(),
			})
		}
		// The session-wide webview event is the page bridge's inbound path.
		// A webview-only plugin must be able to subscribe to it with the
		// ui.webview grant, without asking for the native tree permission.
		permission := domainplugin.PermissionUINative
		if request.Event == domainnativeui.EventWebview {
			permission = domainplugin.PermissionUIWebview
		}
		if denied := d.uiDenied(method, permission); denied != nil {
			return denied
		}
		handle, err := ui.Listen(request.Node, request.Event)
		if err != nil {
			return domainnativeui.EncodeListenResponse(domainnativeui.ListenResponse{
				Status: UIStatusOf(err), Message: err.Error(),
			})
		}
		return domainnativeui.EncodeListenResponse(domainnativeui.ListenResponse{
			Status: domainnativeui.StatusOK, Listener: uint64(handle),
		})
	case domainpluginabi.UiMethodUnlisten:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		handle, err := domainnativeui.DecodeUnlistenRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.Unlisten(Handle(handle)); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodPoll:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		max, err := domainnativeui.DecodePollRequest(call.Request)
		if err != nil {
			return domainnativeui.EncodePollResponse(domainnativeui.PollResponse{
				Status: domainnativeui.StatusInvalid, Message: err.Error(),
			})
		}
		events, err := ui.PollWithinBudget(max)
		if err != nil {
			return domainnativeui.EncodePollResponse(domainnativeui.PollResponse{
				Status: domainnativeui.StatusLimit, Message: err.Error(),
			})
		}
		return domainnativeui.EncodePollResponse(domainnativeui.PollResponse{
			Status: domainnativeui.StatusOK,
			Events: events,
		})
	case domainpluginabi.UiMethodOpenView, domainpluginabi.UiMethodRestore:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeViewOpenRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		host := d.session.viewHost()
		if host == nil {
			return uiStatus(domainnativeui.StatusUnavailable, ErrViewHostUnavailable.Error())
		}
		// The guest names a manifest-local contribution. Qualify it with the
		// caller's plugin id so a guest can never open another plugin's View by
		// supplying a bare local id; the host View port still enforces
		// ownership and rejects an already-foreign qualified id.
		open := ViewOpenRequest{
			ViewID:      domainplugin.QualifiedViewID(d.session.Ref().ID, request.ViewID),
			ContextKey:  request.ContextKey,
			Placement:   request.Placement,
			Mode:        request.Mode,
			TargetTabID: request.TargetTabID,
			TargetSide:  request.TargetSide,
			InstanceID:  request.InstanceID,
			State:       request.State,
		}
		if err := ValidateViewOpen(open); err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		viewContext, err := host.OpenView(d.session.Ref(), open)
		if err != nil {
			return uiStatus(viewHostStatus(err), err.Error())
		}
		if _, ok := d.session.OpenUIView(viewContext.Handle); !ok {
			return uiStatus(domainnativeui.StatusUnavailable, "native ui is not configured")
		}
		d.session.SetUIViewContext(viewContext.Handle, viewContext)
		return domainnativeui.EncodeViewResponse(domainnativeui.ViewResponse{
			Status: domainnativeui.StatusOK, Handle: viewContext.Handle,
			ContextKey: viewContext.ContextKey, HostLabel: viewContext.HostLabel,
		})
	case domainpluginabi.UiMethodClose:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeViewControlRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		host := d.session.viewHost()
		if host == nil {
			return uiStatus(domainnativeui.StatusUnavailable, ErrViewHostUnavailable.Error())
		}
		if err := host.CloseView(d.session.Ref(), request.Handle); err != nil {
			// The user may have closed the View in the shell first. That close
			// already ran the service close path, so the guest's late close is a
			// clean no-op rather than a stale-handle error.
			if errors.Is(err, ErrViewTargetUnknown) && d.session.UIViewClosed(request.Handle) {
				return uiStatus(domainnativeui.StatusOK, "")
			}
			return uiStatus(viewHostStatus(err), err.Error())
		}
		d.session.CloseUIView(request.Handle)
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodFocus:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeViewControlRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		host := d.session.viewHost()
		if host == nil {
			return uiStatus(domainnativeui.StatusUnavailable, ErrViewHostUnavailable.Error())
		}
		if err := host.FocusView(d.session.Ref(), request.Handle); err != nil {
			return uiStatus(viewHostStatus(err), err.Error())
		}
		if !d.session.AttachUI(request.Handle) {
			return uiStatus(domainnativeui.StatusStaleHandle, "unknown view instance")
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodAttach:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeViewControlRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		host := d.session.viewHost()
		if host == nil {
			// A host without a View surface still serves the session-local
			// attach, but has no Host display data to return. It returns the
			// same attach response shape as a host with one: the status
			// envelope, then the handle and empty context fields.
			if !d.session.AttachUI(request.Handle) {
				return uiStatus(domainnativeui.StatusStaleHandle, "unknown view instance")
			}
			return domainnativeui.EncodeViewAttachResponse(domainnativeui.ViewAttachResponse{
				StatusResponse: domainnativeui.StatusResponse{Status: domainnativeui.StatusOK},
				Handle:         request.Handle,
			})
		}
		viewContext, err := host.ViewDisplay(d.session.Ref(), request.Handle)
		if err != nil {
			return uiStatus(viewHostStatus(err), err.Error())
		}
		if !d.session.AttachUI(request.Handle) {
			return uiStatus(domainnativeui.StatusStaleHandle, "unknown view instance")
		}
		// Refresh the recorded context on every attach so ui.context follows a
		// Host rename without another open.
		d.session.SetUIViewContext(request.Handle, viewContext)
		return domainnativeui.EncodeViewAttachResponse(domainnativeui.ViewAttachResponse{
			StatusResponse: domainnativeui.StatusResponse{Status: domainnativeui.StatusOK},
			Handle:         request.Handle,
			ContextKey:     viewContext.ContextKey, HostLabel: viewContext.HostLabel,
		})
	case domainpluginabi.UiMethodContext:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		context := d.session.AttachedUIContext()
		kind := domainnativeui.UIContextLocal
		if context.Kind == domainplugin.ViewContextHost {
			kind = domainnativeui.UIContextHost
		}
		return domainnativeui.EncodeUIContextResponse(domainnativeui.UIContextResponse{
			StatusResponse: domainnativeui.StatusResponse{Status: domainnativeui.StatusOK},
			Kind:           kind,
			HostID:         context.HostID,
			HostLabel:      context.HostLabel,
			Handle:         context.Handle,
		})
	case domainpluginabi.UiMethodStateRead:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		handle := d.session.AttachedUI()
		if handle == "" {
			return domainnativeui.EncodeUIViewStateResponse(domainnativeui.UIViewStateResponse{
				StatusResponse: domainnativeui.StatusResponse{
					Status: domainnativeui.StatusStaleHandle, Message: "no view instance is attached",
				},
			})
		}
		host := d.session.viewHost()
		if host == nil {
			return domainnativeui.EncodeUIViewStateResponse(domainnativeui.UIViewStateResponse{
				StatusResponse: domainnativeui.StatusResponse{
					Status: domainnativeui.StatusUnavailable, Message: ErrViewHostUnavailable.Error(),
				},
			})
		}
		state, err := host.ViewState(d.session.Ref(), handle)
		if err != nil {
			return domainnativeui.EncodeUIViewStateResponse(domainnativeui.UIViewStateResponse{
				StatusResponse: domainnativeui.StatusResponse{
					Status: viewHostStatus(err), Message: err.Error(),
				},
			})
		}
		return domainnativeui.EncodeUIViewStateResponse(domainnativeui.UIViewStateResponse{
			StatusResponse: domainnativeui.StatusResponse{Status: domainnativeui.StatusOK},
			State:          state,
		})
	case domainpluginabi.UiMethodStateWrite:
		if denied := d.uiDenied(method, d.uiEventPipelinePermission()); denied != nil {
			return denied
		}
		state, err := domainnativeui.DecodeUIViewStateWriteRequest(call.Request)
		if err != nil {
			if errors.Is(err, domainnativeui.ErrViewStateTooLarge) {
				return uiStatus(domainnativeui.StatusLimit, err.Error())
			}
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		handle := d.session.AttachedUI()
		if handle == "" {
			return uiStatus(domainnativeui.StatusStaleHandle, "no view instance is attached")
		}
		host := d.session.viewHost()
		if host == nil {
			return uiStatus(domainnativeui.StatusUnavailable, ErrViewHostUnavailable.Error())
		}
		if err := host.SetViewState(d.session.Ref(), handle, state); err != nil {
			return uiStatus(viewHostStatus(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextSet, domainpluginabi.UiMethodTextAppend:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorTextRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if call.Method == domainpluginabi.UiMethodTextAppend {
			_, err = ui.AppendEditorText(request.Node, request.Text)
		} else {
			_, err = ui.SetEditorText(request.Node, request.Offset, request.Remove, request.Text)
		}
		if err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextRead:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorReadRequest(call.Request)
		if err != nil {
			return domainnativeui.EncodeEditorTextResponse(domainnativeui.EditorTextResponse{
				Status: domainnativeui.StatusInvalid, Message: err.Error(),
			})
		}
		text, total, err := ui.ReadEditorText(request.Node, request.Offset, request.Length)
		if err != nil {
			return domainnativeui.EncodeEditorTextResponse(domainnativeui.EditorTextResponse{
				Status: UIStatusOf(err), Offset: request.Offset, Total: total, Message: err.Error(),
			})
		}
		return domainnativeui.EncodeEditorTextResponse(domainnativeui.EditorTextResponse{
			Status: domainnativeui.StatusOK, Offset: request.Offset, Total: total, Text: text,
		})
	case domainpluginabi.UiMethodTextClear:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := decodeUIEditorNode(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.ClearEditorText(request); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextSpans:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorSpansRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.SetEditorSpans(request.Node, request.Spans); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextDiagnostics:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorDiagnosticsRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.SetEditorDiagnostics(request.Node, request.Diagnostics); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextFolds:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorFoldsRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.SetEditorFolds(request.Node, request.Folds); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextCompletions:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := domainnativeui.DecodeEditorCompletionsRequest(call.Request)
		if err != nil {
			return uiStatus(domainnativeui.StatusInvalid, err.Error())
		}
		if err := ui.SetEditorCompletions(request.Node, request.Completions); err != nil {
			return uiStatus(UIStatusOf(err), err.Error())
		}
		return uiStatus(domainnativeui.StatusOK, "")
	case domainpluginabi.UiMethodTextDirty:
		if denied := d.uiDenied(method, domainplugin.PermissionUINative); denied != nil {
			return denied
		}
		request, err := decodeUIEditorNode(call.Request)
		if err != nil {
			return domainnativeui.EncodeEditorDirtyResponse(domainnativeui.EditorDirtyResponse{
				Status: domainnativeui.StatusInvalid, Message: err.Error(),
			})
		}
		ranges, total, err := ui.EditorDirty(request)
		if err != nil {
			return domainnativeui.EncodeEditorDirtyResponse(domainnativeui.EditorDirtyResponse{
				Status: UIStatusOf(err), Total: total, Message: err.Error(),
			})
		}
		if err := ui.ClearEditorDirty(request); err != nil {
			return domainnativeui.EncodeEditorDirtyResponse(domainnativeui.EditorDirtyResponse{
				Status: UIStatusOf(err), Total: total, Ranges: ranges, Message: err.Error(),
			})
		}
		return domainnativeui.EncodeEditorDirtyResponse(domainnativeui.EditorDirtyResponse{
			Status: domainnativeui.StatusOK, Total: total, Ranges: ranges,
		})
	case domainpluginabi.UiMethodPickFile, domainpluginabi.UiMethodPickRemoteFile:
		return d.uiPickFile(ctx, call.Method, call.Request)
	}
	return uiStatus(domainnativeui.StatusInvalid, "unhandled native ui method")
}

// decodeUIEditorNode reads the one-node request shape shared by text_clear and
// text_dirty.
func decodeUIEditorNode(data []byte) (domainnativeui.NodeRef, error) {
	if len(data) != 8 {
		return 0, errors.New("native ui: editor node request must be one u64")
	}
	return domainnativeui.NodeRef(binary.LittleEndian.Uint64(data)), nil
}

// uiPickFile shows the host picker and returns the canonical picked path and
// the access mode the host granted. The method is available only with the
// matching files permission; the picker adds a grant for exactly the picked
// resource rather than widening an existing one.
func (d serviceDispatcher) uiPickFile(ctx context.Context, method uint32, data []byte) []byte {
	if d.session == nil {
		return uiStatus(domainnativeui.StatusUnavailable, ErrServiceUnavailable.Error())
	}
	request, err := domainnativeui.DecodeFilePickRequest(data)
	if err != nil {
		return domainnativeui.EncodeFilePickResponse(domainnativeui.FilePickResponse{
			Status: domainnativeui.StatusInvalid, Message: err.Error(),
		})
	}
	remote := method == domainpluginabi.UiMethodPickRemoteFile
	if request.Remote != remote {
		return domainnativeui.EncodeFilePickResponse(domainnativeui.FilePickResponse{
			Status: domainnativeui.StatusInvalid, Access: request.Access,
			Message: "the file picker method and remote flag disagree",
		})
	}
	permission, ok := filePickPermission(remote, request.Access)
	if !ok {
		return domainnativeui.EncodeFilePickResponse(domainnativeui.FilePickResponse{
			Status: domainnativeui.StatusInvalid, Access: request.Access,
			Message: fmt.Sprintf("unsupported file access %q", request.Access),
		})
	}
	var grant domainplugin.PermissionGrant
	var pickedPath string
	if remote {
		grant, err = d.session.FilesRemotePick(ctx, permission, request.Host)
		if err == nil {
			pickedPath = grant.Scope.Path
		}
	} else {
		pickedPath, grant, err = d.session.FilesPickFile(ctx, permission)
	}
	if err != nil {
		return domainnativeui.EncodeFilePickResponse(domainnativeui.FilePickResponse{
			Status: filePickStatus(err), Access: request.Access, Message: err.Error(),
		})
	}
	scope := grant.Scope
	access := scope.Access
	if access == "" {
		access = request.Access
	}
	return domainnativeui.EncodeFilePickResponse(domainnativeui.FilePickResponse{
		Status: domainnativeui.StatusOK,
		Path:   pickedPath,
		Host:   scope.Host,
		Access: access,
	})
}

func filePickPermission(remote bool, access string) (domainplugin.Permission, bool) {
	switch {
	case !remote && access == domainplugin.FileAccessRead:
		return domainplugin.PermissionFilesRead, true
	case !remote && access == domainplugin.FileAccessWrite:
		return domainplugin.PermissionFilesWrite, true
	case remote && access == domainplugin.FileAccessRead:
		return domainplugin.PermissionFilesRemoteRead, true
	case remote && access == domainplugin.FileAccessWrite:
		return domainplugin.PermissionFilesRemoteWrite, true
	}
	return "", false
}

func filePickStatus(err error) domainnativeui.Status {
	switch {
	case err == nil:
		return domainnativeui.StatusOK
	case errors.Is(err, ErrPermissionNotGranted),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return domainnativeui.StatusDenied
	case errors.Is(err, ErrServiceUnavailable):
		return domainnativeui.StatusUnavailable
	}
	return domainnativeui.StatusInvalid
}

// viewHostStatus maps a shell View port error to the binary status.
func viewHostStatus(err error) domainnativeui.Status {
	switch {
	case err == nil:
		return domainnativeui.StatusOK
	case errors.Is(err, ErrViewHostUnavailable), errors.Is(err, ErrViewTargetUnavailable):
		return domainnativeui.StatusUnavailable
	case errors.Is(err, ErrViewTargetUnknown):
		return domainnativeui.StatusStaleHandle
	case errors.Is(err, ErrViewStateLimit):
		return domainnativeui.StatusLimit
	}
	return domainnativeui.StatusInvalid
}

// uiDenied returns a binary denial response, or nil when the permission is
// held. Denials are audited by ServiceSession.check.
func (d serviceDispatcher) uiDenied(method string, permission domainplugin.Permission) []byte {
	if err := d.session.check(ServiceUI, method, permission, domainplugin.Scope{}); err != nil {
		status := domainnativeui.StatusDenied
		if !IsDenied(err) {
			status = domainnativeui.StatusUnavailable
		}
		return uiStatus(status, err.Error())
	}
	return nil
}

// uiEventPipelinePermission names the grant that lets the guest drain queued
// events. A native plugin uses ui.native; a webview-only plugin uses
// ui.webview for the webview event pipeline.
func (d serviceDispatcher) uiEventPipelinePermission() domainplugin.Permission {
	if d.session.holds(domainplugin.PermissionUINative, domainplugin.Scope{}) {
		return domainplugin.PermissionUINative
	}
	return domainplugin.PermissionUIWebview
}

// uiMethodName maps a stable method id to its IDL name for audit rows.
func uiMethodName(method uint32) (string, bool) {
	switch method {
	case domainpluginabi.UiMethodOpenView:
		return "open_view", true
	case domainpluginabi.UiMethodClose:
		return "close", true
	case domainpluginabi.UiMethodFocus:
		return "focus", true
	case domainpluginabi.UiMethodRestore:
		return "restore", true
	case domainpluginabi.UiMethodDialog:
		return "dialog", true
	case domainpluginabi.UiMethodTheme:
		return "theme", true
	case domainpluginabi.UiMethodLocale:
		return "locale", true
	case domainpluginabi.UiMethodApply:
		return "apply", true
	case domainpluginabi.UiMethodListen:
		return "listen", true
	case domainpluginabi.UiMethodUnlisten:
		return "unlisten", true
	case domainpluginabi.UiMethodPoll:
		return "poll", true
	case domainpluginabi.UiMethodWebviewRespond:
		return "webview_respond", true
	case domainpluginabi.UiMethodAttach:
		return "attach", true
	case domainpluginabi.UiMethodTextSet:
		return "text_set", true
	case domainpluginabi.UiMethodTextAppend:
		return "text_append", true
	case domainpluginabi.UiMethodTextRead:
		return "text_read", true
	case domainpluginabi.UiMethodTextClear:
		return "text_clear", true
	case domainpluginabi.UiMethodTextSpans:
		return "text_spans", true
	case domainpluginabi.UiMethodTextDiagnostics:
		return "text_diagnostics", true
	case domainpluginabi.UiMethodTextFolds:
		return "text_folds", true
	case domainpluginabi.UiMethodTextCompletions:
		return "text_completions", true
	case domainpluginabi.UiMethodTextDirty:
		return "text_dirty", true
	case domainpluginabi.UiMethodPickFile:
		return "pick_file", true
	case domainpluginabi.UiMethodPickRemoteFile:
		return "pick_remote_file", true
	case domainpluginabi.UiMethodContext:
		return "context", true
	case domainpluginabi.UiMethodStateRead:
		return "state_read", true
	case domainpluginabi.UiMethodStateWrite:
		return "state_write", true
	}
	return "", false
}

// uiNativeMethod reports whether the method is part of the ticket 11 native UI
// core. The view-management ids stay reserved until the placements work.
func uiNativeMethod(method uint32) bool {
	switch method {
	case domainpluginabi.UiMethodOpenView, domainpluginabi.UiMethodClose,
		domainpluginabi.UiMethodFocus, domainpluginabi.UiMethodRestore,
		domainpluginabi.UiMethodApply, domainpluginabi.UiMethodListen,
		domainpluginabi.UiMethodUnlisten, domainpluginabi.UiMethodPoll,
		domainpluginabi.UiMethodAttach,
		domainpluginabi.UiMethodTextSet, domainpluginabi.UiMethodTextAppend,
		domainpluginabi.UiMethodTextRead, domainpluginabi.UiMethodTextClear,
		domainpluginabi.UiMethodTextSpans, domainpluginabi.UiMethodTextDiagnostics,
		domainpluginabi.UiMethodTextFolds, domainpluginabi.UiMethodTextCompletions,
		domainpluginabi.UiMethodTextDirty,
		domainpluginabi.UiMethodPickFile, domainpluginabi.UiMethodPickRemoteFile,
		domainpluginabi.UiMethodContext,
		domainpluginabi.UiMethodStateRead, domainpluginabi.UiMethodStateWrite:
		return true
	}
	return false
}

// webviewRespond completes one page bridge request. It is the only ui method
// served under ui.webview instead of ui.native: the page itself is never a
// permission principal, and the backend may only answer a request the host
// previously delivered to it.
func (d serviceDispatcher) webviewRespond(call ServiceCall) []byte {
	if d.session == nil {
		return uiStatus(domainnativeui.StatusUnavailable, ErrServiceUnavailable.Error())
	}
	webview := d.session.Webview()
	if webview == nil {
		return uiStatus(domainnativeui.StatusUnavailable, ErrWebviewUnavailable.Error())
	}
	if err := d.session.check(ServiceUI, "webview_respond",
		domainplugin.PermissionUIWebview, domainplugin.Scope{}); err != nil {
		status := domainnativeui.StatusDenied
		if !IsDenied(err) {
			status = domainnativeui.StatusUnavailable
		}
		return uiStatus(status, err.Error())
	}
	reply, err := domainnativeui.DecodeWebviewReply(call.Request)
	if err != nil {
		return uiStatus(domainnativeui.StatusInvalid, err.Error())
	}
	if err := webview.Reply(reply); err != nil {
		switch {
		case errors.Is(err, ErrWebviewClosed):
			return uiStatus(domainnativeui.StatusClosed, err.Error())
		case errors.Is(err, ErrWebviewRequest):
			return uiStatus(domainnativeui.StatusStaleHandle, err.Error())
		case errors.Is(err, ErrWebviewPayload):
			return uiStatus(domainnativeui.StatusLimit, err.Error())
		case errors.Is(err, ErrWebviewUnavailable):
			return uiStatus(domainnativeui.StatusUnavailable, err.Error())
		}
		return uiStatus(domainnativeui.StatusInvalid, err.Error())
	}
	return uiStatus(domainnativeui.StatusOK, "")
}

func uiStatus(status domainnativeui.Status, message string) []byte {
	return domainnativeui.EncodeStatus(domainnativeui.StatusResponse{Status: status, Message: message})
}
