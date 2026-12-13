/*
 * A module that exports the data-provider request surface. The request payload
 * selects the behavior of one host-to-guest call:
 *   grant - begin an oversized long operation and answer with the grant
 *   work  - heartbeat for 600 ms, then answer; the ordinary data slice a test
 *           passes is much shorter than that
 *   stall - never begin an operation and spin, so the ordinary slice expires
 *
 * Built with clang --target=wasm32 and wasm-ld; see gen.sh.
 */
typedef signed int int32_t;
typedef unsigned int uint32_t;
typedef unsigned char uint8_t;
typedef signed long long int64_t;
typedef unsigned long long uint64_t;

#define EXPORT(name) __attribute__((visibility("default"), export_name(name)))
#define IMPORT(module, name) __attribute__((import_module(module), import_name(name)))

IMPORT("natcatty_host_v1", "now_ns") extern int64_t host_now_ns(void);
IMPORT("natcatty_host_v1", "long_operation_begin") extern uint32_t host_long_operation_begin(uint32_t desired_ms);
IMPORT("natcatty_host_v1", "long_operation_heartbeat") extern int32_t host_long_operation_heartbeat(uint32_t progress, const uint8_t *ptr, int32_t len);
IMPORT("natcatty_host_v1", "long_operation_end") extern int32_t host_long_operation_end(int32_t outcome, const uint8_t *ptr, int32_t len);
IMPORT("natcatty_host_v1", "data_provider_respond") extern int32_t host_data_provider_respond(uint64_t request_id, const uint8_t *ptr, int32_t len);

enum {
  outcome_completed = 0,
  outcome_failed = 1,
  outcome_cancelled = 2,
};

static uint8_t response[96];

EXPORT("natcatty_abi_version") int32_t natcatty_abi_version(void) { return 1; }
EXPORT("natcatty_init") int32_t natcatty_init(void) { return 0; }
/* Keep the request buffer away from the response and static constants. */
EXPORT("natcatty_alloc") uint32_t natcatty_alloc(uint32_t size) { (void)size; return 131072; }
EXPORT("natcatty_poll") int32_t natcatty_poll(void) { return 0; }
EXPORT("natcatty_shutdown") int32_t natcatty_shutdown(void) { return 0; }
EXPORT("natcatty_dispatch") int32_t natcatty_dispatch(uint32_t ptr, uint32_t len) {
  (void)ptr;
  (void)len;
  return 0;
}

static int payload_is(uint32_t ptr, uint32_t len, const char *word, uint32_t word_len) {
  const uint8_t *payload = (const uint8_t *)ptr;
  if (len != word_len) {
    return 0;
  }
  for (uint32_t i = 0; i < word_len; i++) {
    if (payload[i] != (uint8_t)word[i]) {
      return 0;
    }
  }
  return 1;
}

static int32_t respond(uint64_t request_id, const char *text, uint32_t len) {
  for (uint32_t i = 0; i < len; i++) {
    response[i] = (uint8_t)text[i];
  }
  return host_data_provider_respond(request_id, response, (int32_t)len);
}

/* append_millis writes a decimal number after prefix and returns the length. */
static uint32_t append_millis(uint32_t prefix_len, uint32_t millis) {
  uint8_t digits[10];
  uint32_t count = 0;
  do {
    digits[count++] = (uint8_t)('0' + millis % 10);
    millis /= 10;
  } while (millis > 0);
  uint32_t length = prefix_len;
  for (uint32_t i = 0; i < count; i++) {
    response[length++] = digits[count - 1 - i];
  }
  return length;
}

/* run_grant asks for a minute and answers with the granted milliseconds. The
 * test configures a long-operation ceiling above the ordinary data slice, so a
 * live budget grants the request while a runtime without one answers zero. */
static int32_t run_grant(uint64_t request_id) {
  const char prefix[] = "grant:";
  uint32_t prefix_len = (uint32_t)(sizeof(prefix) - 1);
  for (uint32_t i = 0; i < prefix_len; i++) {
    response[i] = (uint8_t)prefix[i];
  }
  uint32_t granted = host_long_operation_begin(60000);
  uint32_t length = append_millis(prefix_len, granted);
  return respond(request_id, (const char *)response, length);
}

/* run_work begins a long operation and heartbeats every 20 ms for 600 ms,
 * which is longer than the ordinary data slice a test passes. */
static int32_t run_work(uint64_t request_id) {
  if (host_long_operation_begin(2000) == 0) {
    return respond(request_id, "work:denied", 11);
  }
  int64_t start = host_now_ns();
  int64_t last = start;
  uint32_t progress = 0;
  for (;;) {
    int64_t now = host_now_ns();
    if (now - last >= 20000000LL) {
      progress++;
      int32_t status = host_long_operation_heartbeat(progress, 0, 0);
      if (status < 0) {
        return -1;
      }
      if (status != 0) {
        host_long_operation_end(outcome_cancelled, 0, 0);
        return respond(request_id, "work:cancelled", 14);
      }
      last = now;
    }
    if (now - start >= 600000000LL) {
      break;
    }
  }
  host_long_operation_end(outcome_completed, 0, 0);
  return respond(request_id, "work:ok", 7);
}

EXPORT("natcatty_data_provider_request") int32_t natcatty_data_provider_request(
    uint64_t request_id, uint32_t method, uint32_t ptr, uint32_t len) {
  (void)method;
  if (payload_is(ptr, len, "grant", 5)) {
    return run_grant(request_id);
  }
  if (payload_is(ptr, len, "work", 4)) {
    return run_work(request_id);
  }
  if (payload_is(ptr, len, "stall", 5)) {
    for (;;) {
    }
  }
  return respond(request_id, "unknown", 7);
}
