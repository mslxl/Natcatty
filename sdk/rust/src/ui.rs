//! Typed native UI nodes and calls.
//!
//! A batch is one atomic retained-tree patch. Guest node ids are u32 inside a
//! batch; the host returns generation-tagged `NodeHandle`s after a successful
//! apply. The host never calls the guest: events arrive only through poll.

use crate::abi_v1::{self, EventKind, NodeKind, PropID, PropValueKind, UIStatus, UIOpKind};
use crate::event::{self, Event};

/// Maximum encoded apply response the convenience calls accept. A batch that
/// creates more handles than this should use the buffer-taking variant.
pub const DEFAULT_RESPONSE_BYTES: usize = 256 * 1024;

/// Largest encoded ui.poll response the host returns.
///
/// The host normally packs events up to a 128 KiB encoded budget and leaves
/// the rest queued in order for the next poll. A single event larger than
/// that budget is returned alone when its response fits this cap. When even
/// one event cannot fit, the host returns `UIStatus::Limit` without draining
/// the queue, so a transport limit never silently loses events.
pub const MAX_POLL_RESPONSE_BYTES: usize = 256 * 1024;

/// Largest response buffer `poll` retries with when the host reports a
/// transport limit. A host that implements the bounded poll protocol never
/// needs a buffer above [`MAX_POLL_RESPONSE_BYTES`]; the retry keeps a plugin
/// compatible with an older host that returned a larger valid response.
pub const MAX_POLL_RETRY_BYTES: usize = 8 * 1024 * 1024;

const _: () = assert!(DEFAULT_RESPONSE_BYTES >= MAX_POLL_RESPONSE_BYTES);

/// Maximum encoded ui.context response.
///
/// The status envelope is 20 bytes, the kind is 4, and every string is a
/// 4-byte length plus its UTF-8 bytes. A stable Host id is a 26-character
/// ULID and the Vault caps a Host label at 255 bytes, so a valid host context
/// needs 20 + 4 + (4 + 26) + (4 + 255) = 313 bytes. This leaves ample headroom
/// for future response fields instead of rejecting a valid maximum label.
const CONTEXT_RESPONSE_BYTES: usize = 1024;

/// Maximum per-instance restore state the host stores, matching the shell's
/// 64 KiB View state bound.
pub const MAX_VIEW_STATE_BYTES: usize = 64 * 1024;

/// Encoded ui.state_read response: the status envelope plus a u32 length and
/// the state.
const VIEW_STATE_RESPONSE_BYTES: usize = 20 + 4 + MAX_VIEW_STATE_BYTES;

/// One property value. Bool values carry 0 or 1 in the integer slot, matching
/// the host wire format.
#[derive(Clone, Debug, PartialEq)]
pub enum Value {
    /// A boolean property.
    Bool(bool),
    /// A signed 64-bit integer property.
    Int(i64),
    /// A 64-bit floating-point property.
    Float(f64),
    /// A UTF-8 string property.
    Str(String),
    /// A node reference property.
    Ref(u64),
}

impl Value {
    const fn kind(&self) -> PropValueKind {
        match self {
            Self::Bool(_) => PropValueKind::Bool,
            Self::Int(_) => PropValueKind::Int,
            Self::Float(_) => PropValueKind::Float,
            Self::Str(_) => PropValueKind::String,
            Self::Ref(_) => PropValueKind::Ref,
        }
    }
}

/// One native UI apply result.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ApplyResult {
    /// The committed tree revision.
    pub revision: u64,
    /// The handles issued for guest node ids.
    pub created: Vec<(u32, u64)>,
}

/// One decoded listener response.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Listener {
    /// The new generation-tagged listener handle.
    pub handle: u64,
}

/// One native UI call failure.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum UiError {
    /// The host returned a status other than ok.
    Status(UIStatus, String),
    /// The host returned a transport failure.
    Transport(i32),
    /// The response payload was malformed.
    Malformed,
    /// The UI transport status was outside the closed vocabulary.
    UnknownStatus(u32),
}

/// Encodes one atomic patch batch.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct BatchBuilder {
    root: u64,
    count: u32,
    ops: Vec<u8>,
}

impl BatchBuilder {
    /// Starts a batch that selects `root` after applying every op.
    pub fn new(root: u64) -> Self {
        Self { root, count: 0, ops: Vec::new() }
    }

    /// Appends a create op for one guest node id.
    pub fn create(&mut self, id: u32, kind: NodeKind) -> &mut Self {
        self.begin(UIOpKind::Create);
        push_u32(&mut self.ops, id);
        push_u32(&mut self.ops, kind.code() as u32);
        self
    }

    /// Appends a destroy op for one node reference.
    pub fn destroy(&mut self, node: u64) -> &mut Self {
        self.begin(UIOpKind::Destroy);
        push_u64(&mut self.ops, node);
        self
    }

    /// Appends an insert op.
    pub fn insert(&mut self, parent: u64, index: u32, child: u64) -> &mut Self {
        self.begin(UIOpKind::Insert);
        push_u64(&mut self.ops, parent);
        push_u32(&mut self.ops, index);
        push_u64(&mut self.ops, child);
        self
    }

    /// Appends a move op.
    pub fn move_node(&mut self, node: u64, parent: u64, index: u32) -> &mut Self {
        self.begin(UIOpKind::Move);
        push_u64(&mut self.ops, node);
        push_u64(&mut self.ops, parent);
        push_u32(&mut self.ops, index);
        self
    }

    /// Appends a set-property op.
    pub fn set_prop(&mut self, node: u64, prop: PropID, value: Value) -> &mut Self {
        self.begin(UIOpKind::SetProp);
        push_u64(&mut self.ops, node);
        push_u32(&mut self.ops, prop.code() as u32);
        push_u32(&mut self.ops, value.kind().code() as u32);
        match value {
            Value::Bool(value) => {
                push_u64(&mut self.ops, u64::from(value));
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, 0);
                push_string(&mut self.ops, "");
            }
            Value::Int(value) => {
                push_u64(&mut self.ops, value as u64);
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, 0);
                push_string(&mut self.ops, "");
            }
            Value::Float(value) => {
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, value.to_bits());
                push_u64(&mut self.ops, 0);
                push_string(&mut self.ops, "");
            }
            Value::Str(value) => {
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, 0);
                push_string(&mut self.ops, &value);
            }
            Value::Ref(value) => {
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, 0);
                push_u64(&mut self.ops, value);
                push_string(&mut self.ops, "");
            }
        }
        self
    }

    /// Appends a set-text op.
    pub fn set_text(&mut self, node: u64, text: &str) -> &mut Self {
        self.begin(UIOpKind::SetText);
        push_u64(&mut self.ops, node);
        push_string(&mut self.ops, text);
        self
    }

    /// Appends a set-children op.
    pub fn set_children(&mut self, node: u64, children: &[u64]) -> &mut Self {
        self.begin(UIOpKind::SetChildren);
        push_u64(&mut self.ops, node);
        push_u32(&mut self.ops, children.len() as u32);
        for child in children {
            push_u64(&mut self.ops, *child);
        }
        self
    }

    /// Encodes the root, op count, and ops.
    pub fn encode(&self) -> Vec<u8> {
        let mut out = Vec::with_capacity(12 + self.ops.len());
        push_u64(&mut out, self.root);
        push_u32(&mut out, self.count);
        out.extend_from_slice(&self.ops);
        out
    }

    fn begin(&mut self, kind: UIOpKind) {
        self.ops.push(kind.code() as u8);
        self.count += 1;
    }
}

/// A small typed node builder. Appending it emits create, properties, text,
/// and children in one deterministic order.
#[derive(Clone, Debug, PartialEq)]
pub struct NodeBuilder {
    /// The guest node id.
    pub id: u32,
    /// The node kind.
    pub kind: NodeKind,
    /// The node text, when set.
    pub text: Option<String>,
    /// Typed properties.
    pub props: Vec<(PropID, Value)>,
    /// Guest ids of direct children.
    pub children: Vec<u32>,
}

impl NodeBuilder {
    /// Starts one node.
    pub fn new(id: u32, kind: NodeKind) -> Self {
        Self { id, kind, text: None, props: Vec::new(), children: Vec::new() }
    }

    /// Sets the node text.
    pub fn text(mut self, text: impl Into<String>) -> Self {
        self.text = Some(text.into());
        self
    }

    /// Adds one property.
    pub fn prop(mut self, prop: PropID, value: Value) -> Self {
        self.props.push((prop, value));
        self
    }

    /// Adds one child guest id.
    pub fn child(mut self, id: u32) -> Self {
        self.children.push(id);
        self
    }

    /// Appends this node to a batch.
    pub fn append_to(self, batch: &mut BatchBuilder) -> &mut BatchBuilder {
        let node = u64::from(self.id);
        batch.create(self.id, self.kind);
        for (prop, value) in self.props {
            batch.set_prop(node, prop, value);
        }
        if let Some(text) = self.text {
            batch.set_text(node, &text);
        }
        if !self.children.is_empty() {
            let children: Vec<u64> = self.children.iter().map(|id| u64::from(*id)).collect();
            batch.set_children(node, &children);
        }
        batch
    }
}

/// Commits one batch through `ui.apply`.
pub fn apply(batch: &BatchBuilder) -> Result<ApplyResult, UiError> {
    apply_with_buffer(batch, DEFAULT_RESPONSE_BYTES)
}

/// Commits one batch with an explicit response buffer size.
pub fn apply_with_buffer(batch: &BatchBuilder, capacity: usize) -> Result<ApplyResult, UiError> {
    let request = batch.encode();
    let mut response = vec![0u8; capacity];
    let reply = abi_v1::service::ui::apply(&request, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_status_response(payload)
}

/// Registers one listener and returns its handle.
pub fn listen(node: u64, kind: EventKind) -> Result<Listener, UiError> {
    let request = event::encode_listen_request(node, kind);
    let mut response = vec![0u8; 256];
    let reply = abi_v1::service::ui::listen(&request, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let handle = cursor.u64();
    let message = cursor.string();
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    Ok(Listener { handle })
}

/// Releases one listener handle.
pub fn unlisten(listener: u64) -> Result<(), UiError> {
    let request = event::encode_unlisten_request(listener);
    let mut response = vec![0u8; 64];
    let reply = abi_v1::service::ui::unlisten(&request, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_status_only(payload)
}

/// Drains queued events. Zero asks for everything the queue holds.
///
/// The host bounds one response to [`MAX_POLL_RESPONSE_BYTES`] and leaves the
/// rest queued, so call repeatedly until an empty vector is returned when a
/// large backlog may be pending.
pub fn poll(max: u32) -> Result<Vec<Event>, UiError> {
    poll_with_buffer(max, MAX_POLL_RESPONSE_BYTES)
}

/// Drains queued events into a response buffer of `response_bytes` bytes.
///
/// A buffer smaller than [`MAX_POLL_RESPONSE_BYTES`] is rejected with a typed
/// [`UIStatus::Limit`] before the host is called, so it cannot drain and lose
/// events that do not fit. A transport limit from an older host is retried
/// with a larger buffer up to [`MAX_POLL_RETRY_BYTES`], so a valid response
/// larger than the default buffer still decodes.
pub fn poll_with_buffer(max: u32, response_bytes: usize) -> Result<Vec<Event>, UiError> {
    if response_bytes < MAX_POLL_RESPONSE_BYTES {
        return Err(UiError::Status(
            UIStatus::Limit,
            format!(
                "poll response buffer of {response_bytes} bytes is below the {} byte host cap",
                MAX_POLL_RESPONSE_BYTES
            ),
        ));
    }
    let request = event::encode_poll_request(max);
    let mut capacity = response_bytes;
    loop {
        let mut response = vec![0u8; capacity];
        let reply = abi_v1::service::ui::poll(&request, &mut response);
        if reply.status == abi_v1::ServiceStatus::Limit.code() &&
            capacity < MAX_POLL_RETRY_BYTES {
            capacity = capacity.saturating_mul(2).min(MAX_POLL_RETRY_BYTES);
            continue;
        }
        let payload = check_status(reply.status, reply.payload)?;
        return match event::decode_poll_response(payload) {
            Ok(parsed) => {
                if parsed.status != UIStatus::Ok {
                    return Err(UiError::Status(parsed.status, parsed.message));
                }
                Ok(parsed.events)
            }
            Err(_) => Err(UiError::Malformed),
        };
    }
}

/// Answers one webview bridge request.
pub fn webview_respond(handle: u64, request_id: u64, status: u32, payload: &str) -> Result<(), UiError> {
    let mut body = Vec::with_capacity(28 + payload.len());
    push_u64(&mut body, handle);
    push_u64(&mut body, request_id);
    push_u32(&mut body, status);
    push_string(&mut body, payload);
    let mut response = vec![0u8; 64];
    let reply = abi_v1::service::ui::webview_respond(&body, &mut response);
    let response_payload = check_status(reply.status, reply.payload)?;
    decode_status_only(response_payload)
}

/// The scope of the context recorded for one native UI session.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ContextKind {
    /// The app-wide context: local profiles plus every Host.
    Local,
    /// One saved Host's context.
    Host,
}

impl ContextKind {
    /// Maps the IDL u32 kind onto the closed vocabulary.
    fn from_code(code: u32) -> Option<Self> {
        match code {
            0 => Some(Self::Local),
            1 => Some(Self::Host),
            _ => None,
        }
    }
}

/// The context of the session the guest most recently attached. `host_id` and
/// `host_label` are empty for a local context. `handle` is the stable instance
/// handle of the attached View, empty before any View is attached.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SessionContext {
    /// The context scope.
    pub kind: ContextKind,
    /// The stable Host id for a host-scoped View.
    pub host_id: String,
    /// The Host display label at the time the host recorded the context.
    pub host_label: String,
    /// The stable instance handle of the attached View.
    pub handle: String,
}

/// Reads the context of the attached View Instance's session.
pub fn context() -> Result<SessionContext, UiError> {
    let mut response = vec![0u8; CONTEXT_RESPONSE_BYTES];
    let reply = abi_v1::service::ui::context(&[], &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_context_response(payload)
}

/// Decodes one ui.context response: the status envelope, the kind, the Host
/// id, the Host label, and the attached instance handle.
fn decode_context_response(payload: &[u8]) -> Result<SessionContext, UiError> {
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let _revision = cursor.u64();
    let message = cursor.string();
    let created = cursor.u32();
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    if created != 0 {
        return Err(UiError::Malformed);
    }
    let kind = ContextKind::from_code(cursor.u32()).ok_or(UiError::Malformed)?;
    Ok(SessionContext {
        kind,
        host_id: cursor.string(),
        host_label: cursor.string(),
        handle: cursor.string(),
    })
}

/// Opens one View Contribution and returns its stable instance handle. The
/// `view_id` is the manifest-local id (for example `workbench`); the host
/// qualifies it with the calling plugin's id. The host resolves the placement
/// and Host context; the guest supplies neither an instance policy nor a Host
/// id.
pub fn open_view(view_id: &str, placement: &str) -> Result<String, UiError> {
    let mut body = Vec::new();
    push_string(&mut body, view_id);
    push_string(&mut body, "");
    push_string(&mut body, placement);
    push_string(&mut body, "");
    push_string(&mut body, "");
    push_string(&mut body, "");
    push_string(&mut body, "");
    push_u32(&mut body, 0);
    let mut response = vec![0u8; 1024];
    let reply = abi_v1::service::ui::open_view(&body, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_view_response(payload)
}

/// Decodes one open_view response.
fn decode_view_response(payload: &[u8]) -> Result<String, UiError> {
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let handle = cursor.string();
    let message = cursor.string();
    let _context_key = cursor.string();
    let _host_label = cursor.string();
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    Ok(handle)
}

/// Reads the bounded opaque restore state of the attached View Instance.
pub fn read_state() -> Result<Vec<u8>, UiError> {
    let mut response = vec![0u8; VIEW_STATE_RESPONSE_BYTES];
    let reply = abi_v1::service::ui::state_read(&[], &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_view_state_response(payload)
}

/// Replaces the bounded opaque restore state of the attached View Instance.
/// The host rejects state above [`MAX_VIEW_STATE_BYTES`].
pub fn write_state(state: &[u8]) -> Result<(), UiError> {
    if state.len() > MAX_VIEW_STATE_BYTES {
        return Err(UiError::Malformed);
    }
    let mut body = Vec::with_capacity(4 + state.len());
    push_u32(&mut body, state.len() as u32);
    body.extend_from_slice(state);
    let mut response = vec![0u8; 64];
    let reply = abi_v1::service::ui::state_write(&body, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_status_only(payload)
}

/// Decodes one ui.state_read response.
fn decode_view_state_response(payload: &[u8]) -> Result<Vec<u8>, UiError> {
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let _revision = cursor.u64();
    let message = cursor.string();
    let _created = cursor.u32();
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    let size = cursor.u32() as usize;
    if size > MAX_VIEW_STATE_BYTES {
        return Err(UiError::Malformed);
    }
    cursor.bytes(size).map(|state| state.to_vec())
}

/// Maximum editor text the host stores for one code editor.
pub const MAX_EDITOR_BYTES: usize = 1 << 20;

/// Largest editor text chunk one ui.text_set, text_append, or text_read call
/// carries.
pub const EDITOR_CHUNK_BYTES: usize = 64 << 10;

/// Encoded editor text response: status, offset, total, the text, and the
/// message.
const EDITOR_TEXT_RESPONSE_BYTES: usize =
    12 + 4 + EDITOR_CHUNK_BYTES + 4 + 1024;

/// Replaces the whole text of one code editor in bounded chunks. The host
/// bounds one editor at [`MAX_EDITOR_BYTES`].
pub fn set_editor_text(node: u64, text: &str) -> Result<(), UiError> {
    if text.len() > MAX_EDITOR_BYTES {
        return Err(UiError::Malformed);
    }
    let mut clear = Vec::with_capacity(8);
    push_u64(&mut clear, node);
    let mut response = vec![0u8; 64];
    let reply = abi_v1::service::ui::text_clear(&clear, &mut response);
    let payload = check_status(reply.status, reply.payload)?;
    decode_status_only(payload)?;

    let mut offset = 0usize;
    let mut first = true;
    while offset < text.len() {
        let end = chunk_end(text, offset, EDITOR_CHUNK_BYTES);
        let chunk = &text[offset..end];
        let mut body = Vec::with_capacity(16 + chunk.len());
        push_u64(&mut body, node);
        push_u32(&mut body, 0);
        push_u32(&mut body, 0);
        push_string(&mut body, chunk);
        let reply = if first {
            abi_v1::service::ui::text_set(&body, &mut response)
        } else {
            abi_v1::service::ui::text_append(&body, &mut response)
        };
        let payload = check_status(reply.status, reply.payload)?;
        decode_status_only(payload)?;
        first = false;
        offset = end;
    }
    Ok(())
}

/// Reads the whole text of one code editor in bounded chunks.
pub fn editor_text(node: u64) -> Result<String, UiError> {
    let mut out = Vec::new();
    let mut offset = 0usize;
    loop {
        let mut body = Vec::with_capacity(16);
        push_u64(&mut body, node);
        push_u32(&mut body, offset as u32);
        push_u32(&mut body, EDITOR_CHUNK_BYTES as u32);
        let mut response = vec![0u8; EDITOR_TEXT_RESPONSE_BYTES];
        let reply = abi_v1::service::ui::text_read(&body, &mut response);
        let payload = check_status(reply.status, reply.payload)?;
        let mut cursor = Reader::new(payload);
        let status = decode_status(cursor.u32())?;
        let _ = cursor.u32();
        let total = cursor.u32() as usize;
        // Keep the raw bytes. A chunk boundary may fall inside a multi-byte
        // rune, so each chunk cannot be decoded on its own; joining first also
        // keeps the offset measured in bytes, which is what the host expects.
        let text = cursor.bytes_field().to_vec();
        let message = cursor.string();
        if status != UIStatus::Ok {
            return Err(UiError::Status(status, message));
        }
        if total > MAX_EDITOR_BYTES || offset > total {
            return Err(UiError::Malformed);
        }
        if !text.is_empty() {
            out.extend_from_slice(&text);
            offset += text.len();
        }
        if offset >= total || text.is_empty() {
            return Ok(decode_editor_text(&out));
        }
    }
}

/// decode_editor_text decodes joined editor bytes. Chunks are concatenated
/// before this step so a rune split across a host chunk boundary stays valid.
fn decode_editor_text(bytes: &[u8]) -> String {
    String::from_utf8_lossy(bytes).into_owned()
}

fn chunk_end(text: &str, offset: usize, limit: usize) -> usize {
    let mut end = (offset + limit).min(text.len());
    while end > offset && !text.is_char_boundary(end) {
        end -= 1;
    }
    end
}

fn check_status(status: i32, payload: &[u8]) -> Result<&[u8], UiError> {
    if status != 0 {
        return Err(UiError::Transport(status));
    }
    if payload.is_empty() {
        return Err(UiError::Malformed);
    }
    Ok(payload)
}

fn decode_status(code: u32) -> Result<UIStatus, UiError> {
    UIStatus::from_code(code as i32).ok_or(UiError::UnknownStatus(code))
}

fn decode_status_only(payload: &[u8]) -> Result<(), UiError> {
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let _revision = cursor.u64();
    let message = cursor.string();
    let _created = cursor.u32();
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    Ok(())
}

fn decode_status_response(payload: &[u8]) -> Result<ApplyResult, UiError> {
    let mut cursor = Reader::new(payload);
    let status = decode_status(cursor.u32())?;
    let revision = cursor.u64();
    let message = cursor.string();
    let count = cursor.u32();
    let mut created = Vec::with_capacity(count as usize);
    for _ in 0..count {
        created.push((cursor.u32(), cursor.u64()));
    }
    if status != UIStatus::Ok {
        return Err(UiError::Status(status, message));
    }
    Ok(ApplyResult { revision, created })
}

struct Reader<'a> {
    data: &'a [u8],
    position: usize,
}

impl<'a> Reader<'a> {
    const fn new(data: &'a [u8]) -> Self { Self { data, position: 0 } }

    fn take(&mut self, count: usize) -> &'a [u8] {
        if self.position + count > self.data.len() {
            self.position = self.data.len();
            return &[];
        }
        let slice = &self.data[self.position..self.position + count];
        self.position += count;
        slice
    }

    /// bytes reads exactly count bytes and reports truncation instead of
    /// returning an empty slice.
    fn bytes(&mut self, count: usize) -> Result<&'a [u8], UiError> {
        if self.position + count > self.data.len() {
            return Err(UiError::Malformed);
        }
        Ok(self.take(count))
    }

    fn u32(&mut self) -> u32 {
        let bytes = self.take(4);
        if bytes.len() != 4 { return 0; }
        u32::from_le_bytes([bytes[0], bytes[1], bytes[2], bytes[3]])
    }

    fn u64(&mut self) -> u64 {
        let bytes = self.take(8);
        if bytes.len() != 8 { return 0; }
        u64::from_le_bytes([
            bytes[0], bytes[1], bytes[2], bytes[3],
            bytes[4], bytes[5], bytes[6], bytes[7],
        ])
    }

    fn string(&mut self) -> String {
        let length = self.u32() as usize;
        let bytes = self.take(length);
        String::from_utf8_lossy(bytes).into_owned()
    }

    /// bytes_field reads a length-prefixed byte field without decoding it.
    fn bytes_field(&mut self) -> &'a [u8] {
        let length = self.u32() as usize;
        self.take(length)
    }
}

fn push_u32(out: &mut Vec<u8>, value: u32) {
    out.extend_from_slice(&value.to_le_bytes());
}

fn push_u64(out: &mut Vec<u8>, value: u64) {
    out.extend_from_slice(&value.to_le_bytes());
}

fn push_string(out: &mut Vec<u8>, value: &str) {
    push_u32(out, value.len() as u32);
    out.extend_from_slice(value.as_bytes());
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn node_builder_encodes_the_host_wire_layout() {
        let mut batch = BatchBuilder::new(1);
        NodeBuilder::new(1, NodeKind::Container)
            .prop(PropID::Layout, Value::Int(1))
            .child(2)
            .append_to(&mut batch);
        NodeBuilder::new(2, NodeKind::Text).text("Count: 0").append_to(&mut batch);
        let encoded = batch.encode();
        assert_eq!(u64::from_le_bytes(encoded[0..8].try_into().unwrap()), 1);
        assert_eq!(u32::from_le_bytes(encoded[8..12].try_into().unwrap()), 5);
        assert_eq!(encoded[12], UIOpKind::Create.code() as u8);
        assert_eq!(encoded[13..17], 1u32.to_le_bytes());
        assert_eq!(encoded[17..21], (NodeKind::Container.code() as u32).to_le_bytes());
        assert!(encoded.len() > 60);
    }

    #[test]
    fn status_response_decodes_created_handles() {
        let mut payload = Vec::new();
        push_u32(&mut payload, UIStatus::Ok.code() as u32);
        push_u64(&mut payload, 7);
        push_string(&mut payload, "");
        push_u32(&mut payload, 1);
        push_u32(&mut payload, 3);
        push_u64(&mut payload, 0x0000_0002_0000_0003);
        let result = decode_status_response(&payload).unwrap();
        assert_eq!(result.revision, 7);
        assert_eq!(result.created, vec![(3, 0x0000_0002_0000_0003)]);
    }

    #[test]
    fn editor_chunks_may_split_a_multibyte_rune() {
        // The host chunk boundary lands inside the two-byte "é". Decoding each
        // chunk alone would replace both halves; joining first preserves it.
        let text = format!("{}é-tail", "a".repeat(EDITOR_CHUNK_BYTES - 1));
        let bytes = text.as_bytes();
        assert_eq!(bytes[EDITOR_CHUNK_BYTES - 1], 0xC3);
        assert_eq!(bytes[EDITOR_CHUNK_BYTES], 0xA9);
        let first = &bytes[..EDITOR_CHUNK_BYTES];
        let second = &bytes[EDITOR_CHUNK_BYTES..];
        let mut joined = first.to_vec();
        joined.extend_from_slice(second);
        assert_eq!(decode_editor_text(&joined), text);
    }

    fn context_payload(kind: u32, host_id: &str, label: &str, handle: &str) -> Vec<u8> {
        let mut payload = Vec::new();
        push_u32(&mut payload, UIStatus::Ok.code() as u32);
        push_u64(&mut payload, 0);
        push_string(&mut payload, "");
        push_u32(&mut payload, 0);
        push_u32(&mut payload, kind);
        push_string(&mut payload, host_id);
        push_string(&mut payload, label);
        push_string(&mut payload, handle);
        payload
    }

    #[test]
    fn context_response_decodes_kind_host_id_and_label() {
        let host = decode_context_response(&context_payload(1, "host-1", "Web", "vi-7")).unwrap();
        assert_eq!(host.kind, ContextKind::Host);
        assert_eq!(host.host_id, "host-1");
        assert_eq!(host.host_label, "Web");
        assert_eq!(host.handle, "vi-7");
        let local = decode_context_response(&context_payload(0, "", "", "")).unwrap();
        assert_eq!(local.kind, ContextKind::Local);
        assert_eq!(local.host_id, "");
        assert_eq!(decode_context_response(&context_payload(9, "", "", "")), Err(UiError::Malformed));
    }

    // A 26-character Host id and a 255-byte label are both valid; together
    // they exceed the old 256-byte convenience buffer even though the encoded
    // response is only 313 bytes. The mock host applies the same response-cap
    // rule as the real runtime, so this test would fail with ServiceStatusLimit
    // if the buffer regressed.
    #[test]
    fn context_accepts_the_maximum_host_id_and_label() {
        let _serial = crate::mock::TEST_LOCK.lock().unwrap_or_else(|p| p.into_inner());
        let host_id = "01ARZ3NDEKTSV4RRFFQ69G5FAV".to_string();
        let label = "L".repeat(255);
        let handle_id = "vi-0123456789abcdef".to_string();
        let payload = context_payload(1, &host_id, &label, &handle_id);
        assert_eq!(payload.len(), 313 + 4 + handle_id.len());
        assert!(payload.len() <= CONTEXT_RESPONSE_BYTES);

        let mock = crate::mock::MockHost::new();
        let handle = mock.install();
        handle.with(|state| {
            state.responses.insert(
                ("ui".to_string(), abi_v1::service::ui::METHOD_CONTEXT),
                payload,
            );
        });
        let session = context().expect("maximum host context must fit the response buffer");
        assert_eq!(session.kind, ContextKind::Host);
        assert_eq!(session.host_id, host_id);
        assert_eq!(session.host_label, label);
        handle.uninstall();
    }

    fn state_payload(status: UIStatus, state: &[u8]) -> Vec<u8> {
        let mut payload = Vec::new();
        push_u32(&mut payload, status.code() as u32);
        push_u64(&mut payload, 0);
        push_string(&mut payload, "");
        push_u32(&mut payload, 0);
        push_u32(&mut payload, state.len() as u32);
        payload.extend_from_slice(state);
        payload
    }

    #[test]
    fn state_response_decodes_the_opaque_bytes() {
        let state = decode_view_state_response(&state_payload(UIStatus::Ok, b"restore"))
            .expect("valid state response");
        assert_eq!(state, b"restore");
        let empty = decode_view_state_response(&state_payload(UIStatus::Ok, b""))
            .expect("empty state is valid");
        assert!(empty.is_empty());
        assert!(matches!(
            decode_view_state_response(&state_payload(UIStatus::StaleHandle, b"")),
            Err(UiError::Status(UIStatus::StaleHandle, _))
        ));
    }

    #[test]
    fn state_response_rejects_a_truncated_payload() {
        let mut payload = state_payload(UIStatus::Ok, b"restore");
        payload.truncate(payload.len() - 1);
        assert_eq!(decode_view_state_response(&payload), Err(UiError::Malformed));
    }
}
