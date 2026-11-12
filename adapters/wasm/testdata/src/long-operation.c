/*
 * A module that uses the long-operation imports during dispatch. The command
 * selects the behavior:
 *   work   - heartbeat for 900 ms, report progress, then complete
 *   cancel - keep heartbeating until the host requests cancellation
 *   stall  - heartbeat once, then spin without heartbeating
 *   grant  - ask for an oversized grant and report the granted milliseconds
 *   silent - send five heartbeats with the optional message omitted
 *   silent-cancel - heartbeat without a message until the host cancels
 *
 * Built with clang --target=wasm32 and wasm-ld; see gen.sh.
 */
typedef signed int int32_t;
typedef unsigned int uint32_t;
typedef unsigned char uint8_t;
typedef signed long long int64_t;

#define EXPORT(name) __attribute__((visibility("default"), export_name(name)))
#define IMPORT(module, name) __attribute__((import_module(module), import_name(name)))

IMPORT("natcatty_host_v1", "now_ns") extern int64_t host_now_ns(void);
IMPORT("natcatty_host_v1", "output_write") extern int32_t host_output_write(const uint8_t *ptr, int32_t len);
IMPORT("natcatty_host_v1", "long_operation_begin") extern uint32_t host_long_operation_begin(uint32_t desired_ms);
IMPORT("natcatty_host_v1", "long_operation_heartbeat") extern int32_t host_long_operation_heartbeat(uint32_t progress, const uint8_t *ptr, int32_t len);
IMPORT("natcatty_host_v1", "long_operation_end") extern int32_t host_long_operation_end(int32_t outcome, const uint8_t *ptr, int32_t len);

enum {
  outcome_completed = 0,
  outcome_failed = 1,
  outcome_cancelled = 2,
};

static const uint8_t msg_denied[] = "long denied";
static const uint8_t msg_step[] = "step";
static const uint8_t msg_done[] = "long ok";
static const uint8_t msg_detail[] = "finished";
static const uint8_t msg_stopped[] = "long cancelled";
static const uint8_t msg_expired[] = "long expired";

EXPORT("natcatty_abi_version") int32_t natcatty_abi_version(void) { return 1; }
EXPORT("natcatty_init") int32_t natcatty_init(void) { return 0; }
/* Keep the command buffer away from the static constants above. */
EXPORT("natcatty_alloc") uint32_t natcatty_alloc(uint32_t size) { (void)size; return 131072; }
EXPORT("natcatty_poll") int32_t natcatty_poll(void) { return 0; }
EXPORT("natcatty_shutdown") int32_t natcatty_shutdown(void) { return 0; }

static int command_is(uint32_t ptr, uint32_t len, const char *word, uint32_t word_len) {
  const uint8_t *command = (const uint8_t *)ptr;
  if (len != word_len) {
    return 0;
  }
  for (uint32_t i = 0; i < word_len; i++) {
    if (command[i] != (uint8_t)word[i]) {
      return 0;
    }
  }
  return 1;
}

static uint32_t write_millis(uint32_t millis, uint8_t *buffer) {
  uint8_t digits[10];
  uint32_t count = 0;
  do {
    digits[count++] = (uint8_t)('0' + millis % 10);
    millis /= 10;
  } while (millis > 0);
  for (uint32_t i = 0; i < count; i++) {
    buffer[i] = digits[count - 1 - i];
  }
  return count;
}

/* run_work heartbeats every 20 ms until duration_ms elapsed, then ends with
 * the completed outcome. A cancellation request from the host ends it early. */
static int32_t run_work(uint32_t duration_ms) {
  if (host_long_operation_begin(5000) == 0) {
    host_output_write(msg_denied, sizeof(msg_denied) - 1);
    return -1;
  }
  int64_t start = host_now_ns();
  int64_t last = start;
  uint32_t progress = 0;
  for (;;) {
    int64_t now = host_now_ns();
    if (now - last >= 20000000LL) {
      progress++;
      int32_t status = host_long_operation_heartbeat(progress, msg_step, sizeof(msg_step) - 1);
      if (status < 0) {
        return -1;
      }
      if (status == 1) {
        host_long_operation_end(outcome_cancelled, 0, 0);
        host_output_write(msg_stopped, sizeof(msg_stopped) - 1);
        return 0;
      }
      if (status == 2) {
        host_output_write(msg_expired, sizeof(msg_expired) - 1);
        return -1;
      }
      last = now;
    }
    if (now - start >= (int64_t)duration_ms * 1000000LL) {
      break;
    }
  }
  host_long_operation_end(outcome_completed, msg_detail, sizeof(msg_detail) - 1);
  host_output_write(msg_done, sizeof(msg_done) - 1);
  return 0;
}

/* run_grant asks for ten minutes, which the host clamps to its configured
 * cap, and reports the granted value so the test can check the bound. */
static int32_t run_grant(void) {
  uint32_t granted = host_long_operation_begin(600000);
  if (granted == 0) {
    host_output_write(msg_denied, sizeof(msg_denied) - 1);
    return -1;
  }
  uint8_t digits[10];
  uint32_t count = write_millis(granted, digits);
  host_long_operation_end(outcome_completed, 0, 0);
  return host_output_write(digits, (int32_t)count) < 0 ? -1 : 0;
}

/* run_silent sends count heartbeats with the optional message omitted. Every
 * one is still a progress report the host must deliver. */
static int32_t run_silent(uint32_t count) {
  if (host_long_operation_begin(5000) == 0) {
    host_output_write(msg_denied, sizeof(msg_denied) - 1);
    return -1;
  }
  for (uint32_t step = 1; step <= count; step++) {
    int32_t status = host_long_operation_heartbeat(step, 0, 0);
    if (status < 0) {
      return -1;
    }
    if (status == 1) {
      host_long_operation_end(outcome_cancelled, 0, 0);
      host_output_write(msg_stopped, sizeof(msg_stopped) - 1);
      return 0;
    }
    if (status == 2) {
      host_output_write(msg_expired, sizeof(msg_expired) - 1);
      return -1;
    }
  }
  host_long_operation_end(outcome_completed, 0, 0);
  host_output_write(msg_done, sizeof(msg_done) - 1);
  return 0;
}

/* run_silent_until_cancel heartbeats without a message every 20 ms until the
 * host requests cancellation. */
static int32_t run_silent_until_cancel(void) {
  if (host_long_operation_begin(5000) == 0) {
    host_output_write(msg_denied, sizeof(msg_denied) - 1);
    return -1;
  }
  int64_t last = host_now_ns();
  uint32_t progress = 0;
  for (;;) {
    int64_t now = host_now_ns();
    if (now - last >= 20000000LL) {
      progress++;
      int32_t status = host_long_operation_heartbeat(progress, 0, 0);
      if (status < 0) {
        return -1;
      }
      if (status == 1) {
        host_long_operation_end(outcome_cancelled, 0, 0);
        host_output_write(msg_stopped, sizeof(msg_stopped) - 1);
        return 0;
      }
      if (status == 2) {
        host_output_write(msg_expired, sizeof(msg_expired) - 1);
        return -1;
      }
      last = now;
    }
  }
}

EXPORT("natcatty_dispatch") int32_t natcatty_dispatch(uint32_t ptr, uint32_t len) {
  if (command_is(ptr, len, "silent", 6)) {
    return run_silent(5);
  }
  if (command_is(ptr, len, "silent-cancel", 13)) {
    return run_silent_until_cancel();
  }
  if (command_is(ptr, len, "stall", 5)) {
    if (host_long_operation_begin(5000) == 0) {
      return -1;
    }
    host_long_operation_heartbeat(1, msg_step, sizeof(msg_step) - 1);
    for (;;) {
    }
  }
  if (command_is(ptr, len, "grant", 5)) {
    return run_grant();
  }
  if (command_is(ptr, len, "cancel", 6)) {
    return run_work(30000);
  }
  return run_work(900);
}
