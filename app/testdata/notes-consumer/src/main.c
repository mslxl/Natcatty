#include "natcatty_v1.h"

typedef unsigned char byte;

#define SERVICES_METHOD_INVOKE 1u
#define SERVICES_METHOD_SUBSCRIBE 6u
#define SERVICES_METHOD_POLL 7u

__attribute__((import_module("natcatty:svc/services_v1"), import_name("call")))
extern natcatty_i32 notes_services_call(natcatty_u32 method,
                                        const byte *request,
                                        natcatty_u32 request_len,
                                        byte *response,
                                        natcatty_u32 response_cap);

static byte response[32768];
static char handle[128];
static byte scratch[4096];

static natcatty_u32 text_length(const char *text) {
  natcatty_u32 length = 0;
  while (text[length] != '\0') {
    length++;
  }
  return length;
}

static natcatty_i32 emit(const char *text) {
  return natcatty_host_output_write(
      (natcatty_u32)(unsigned long)text, (natcatty_i32)text_length(text));
}

static natcatty_i32 call_service(natcatty_u32 method, const char *request,
                                 natcatty_u32 request_len) {
  natcatty_u32 index;
  for (index = 0; index < sizeof(response); index++) {
    response[index] = 0;
  }
  return notes_services_call(method, (const byte *)request, request_len,
                             response, (natcatty_u32)(sizeof(response) - 1));
}

static void copy_handle(void) {
  static const char key[] = "\"handle\":\"";
  natcatty_u32 index = 0;
  natcatty_u32 out = 0;
  while (index + sizeof(key) - 1 < sizeof(response) &&
         response[index] != '\0') {
    natcatty_u32 matched = 1;
    natcatty_u32 part;
    for (part = 0; part + 1 < sizeof(key); part++) {
      if (response[index + part] != (byte)key[part]) {
        matched = 0;
        break;
      }
    }
    if (matched) {
      index += (natcatty_u32)(sizeof(key) - 1);
      while (index < sizeof(response) && response[index] != '"' &&
             response[index] != '\0' && out + 1 < sizeof(handle)) {
        handle[out++] = (char)response[index++];
      }
      handle[out] = '\0';
      return;
    }
    index++;
  }
  handle[0] = '\0';
}

static natcatty_i32 show_response(const char *label, natcatty_i32 status) {
  if (emit(label) < 0 || emit((const char *)response) < 0 ||
      emit("\n") < 0) {
    return -1;
  }
  return status;
}

NATCATTY_EXPORT_ABI_VERSION natcatty_i32 natcatty_abi_version(void) {
  return NATCATTY_ABI_VERSION;
}

NATCATTY_EXPORT_INIT natcatty_i32 natcatty_init(void) {
  return natcatty_guest_init();
}

NATCATTY_EXPORT_DISPATCH natcatty_i32 natcatty_dispatch(natcatty_u32 command_ptr,
                                                        natcatty_u32 command_len) {
  static const char subscribe_request[] =
      "{\"service\":\"plugin.natcatty.notes.api\",\"event\":\"note_changed\"}";
  static const char create_request[] =
      "{\"service\":\"plugin.natcatty.notes.api\",\"method\":\"notes_create\","
      "\"payload\":{\"title\":\"Consumer Note\",\"body\":\"created by "
      "consumer\",\"groupPath\":\"ops\"}}";
  char poll_request[256];
  natcatty_u32 poll_length = 0;
  natcatty_u32 index;
  natcatty_i32 status;
  (void)command_ptr;
  (void)command_len;

  status = call_service(SERVICES_METHOD_SUBSCRIBE, subscribe_request,
                        (natcatty_u32)(sizeof(subscribe_request) - 1));
  copy_handle();
  if (show_response("subscribe=", status) < 0) {
    return -1;
  }
  if (handle[0] == '\0') {
    return emit("consumer.done\n") < 0 ? -1 : 0;
  }

  status = call_service(SERVICES_METHOD_INVOKE, create_request,
                        (natcatty_u32)(sizeof(create_request) - 1));
  if (show_response("create=", status) < 0) {
    return -1;
  }

  static const char prefix[] = "{\"handle\":\"";
  for (index = 0; index + 1 < sizeof(prefix); index++) {
    poll_request[poll_length++] = prefix[index];
  }
  for (index = 0; handle[index] != '\0' && poll_length + 1 < sizeof(poll_request);
       index++) {
    poll_request[poll_length++] = handle[index];
  }
  static const char suffix[] = "\",\"limit\":8}";
  for (index = 0; index + 1 < sizeof(suffix) && poll_length + 1 < sizeof(poll_request);
       index++) {
    poll_request[poll_length++] = suffix[index];
  }
  poll_request[poll_length] = '\0';

  status = call_service(SERVICES_METHOD_POLL, poll_request, poll_length);
  if (show_response("poll=", status) < 0) {
    return -1;
  }
  return emit("consumer.done\n") < 0 ? -1 : 0;
}

NATCATTY_EXPORT_SCRATCH natcatty_u32 natcatty_scratch(void) {
  return NATCATTY_PTR(scratch);
}

NATCATTY_EXPORT_POLL natcatty_i32 natcatty_poll(void) { return 0; }

NATCATTY_EXPORT_SHUTDOWN natcatty_i32 natcatty_shutdown(void) { return 0; }
