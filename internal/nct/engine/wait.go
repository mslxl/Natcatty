package engine

// ScreenState is the screen size and cursor row a script sees through
// nct.screen.rows, nct.screen.cols, and nct.screen.currentRow. The supervisor
// supplies the values at run start; getText refreshes them.
type ScreenState struct {
	Rows       int
	Cols       int
	CurrentRow int
}

// nctWaitPrelude adds the wait and screen-read methods to the nct.screen
// object installed by nctPrelude. Structured arguments travel as a JSON
// string through the same host callback as the simple methods, so the worker
// protocol gains no new frame type.
//
// Wait patterns follow upstream: waitForText is always literal, waitFor treats
// a plain string as literal and a /regex/flags string as a regular expression,
// waitForRegex makes plain strings dotAll, and a RegExp object keeps its own
// flags. waitForAny returns the matching pattern's index.
const nctWaitPrelude = `
function __nctPatternValue(pattern) {
  if (pattern instanceof RegExp) {
    return { type: "regex", source: pattern.source, flags: pattern.flags };
  }
  return { type: "string", value: pattern === undefined || pattern === null ? "" : String(pattern) };
}
function __nctAssertWaitPattern(pattern, method) {
  if (!(pattern instanceof RegExp) && typeof pattern !== "string") {
    throw new TypeError(method + " pattern must be a string or RegExp");
  }
  return __nctPatternValue(pattern);
}
function __nctWaitTimeout(value, fallback) {
  if (value === undefined) return fallback;
  const number = Number(value);
  if (!Number.isFinite(number) || number < 0) return 0;
  return Math.floor(number);
}
function __nctScreenResult(raw) {
  const result = JSON.parse(raw);
  globalThis.__nctScreen = {
    rows: result.rows,
    cols: result.cols,
    currentRow: result.currentRow
  };
  return result;
}
const __nctScreenMethods = globalThis.nct.screen;
__nctScreenMethods.waitFor = function (pattern, timeoutMs) {
  const request = {
    pattern: __nctAssertWaitPattern(pattern, "waitFor"),
    timeoutMs: __nctWaitTimeout(timeoutMs, 30000)
  };
  return __nctCall("screen.waitFor", JSON.stringify(request)).then(function (raw) {
    return JSON.parse(raw).value;
  });
};
__nctScreenMethods.waitForText = function (text, timeoutMs) {
  if (typeof text !== "string") {
    throw new TypeError("waitForText pattern must be a string");
  }
  const request = {
    pattern: { type: "string", value: text },
    timeoutMs: __nctWaitTimeout(timeoutMs, 30000)
  };
  return __nctCall("screen.waitForText", JSON.stringify(request)).then(function (raw) {
    return JSON.parse(raw).value;
  });
};
__nctScreenMethods.waitForRegex = function (pattern, timeoutMs) {
  const request = {
    pattern: __nctAssertWaitPattern(pattern, "waitForRegex"),
    timeoutMs: __nctWaitTimeout(timeoutMs, 30000)
  };
  return __nctCall("screen.waitForRegex", JSON.stringify(request)).then(function (raw) {
    return JSON.parse(raw).value;
  });
};
__nctScreenMethods.waitForAny = function (patterns, timeoutMs) {
  if (!Array.isArray(patterns) || patterns.length === 0) {
    throw new TypeError("waitForAny requires a non-empty patterns array");
  }
  const prepared = patterns.map(function (pattern) {
    return __nctAssertWaitPattern(pattern, "waitFor");
  });
  const request = {
    patterns: prepared,
    timeoutMs: __nctWaitTimeout(timeoutMs, 30000)
  };
  return __nctCall("screen.waitForAny", JSON.stringify(request)).then(function (raw) {
    return JSON.parse(raw).index;
  });
};
__nctScreenMethods.waitForPrompt = function (timeoutMs) {
  const request = { timeoutMs: __nctWaitTimeout(timeoutMs, 60000) };
  return __nctCall("screen.waitForPrompt", JSON.stringify(request)).then(function (raw) {
    return JSON.parse(raw).index;
  });
};
__nctScreenMethods.getText = function (startRow, endRow) {
  const request = {};
  if (typeof startRow === "number") {
    request.startRow = startRow;
  }
  if (typeof endRow === "number") {
    request.endRow = endRow;
  }
  return __nctCall("screen.getText", JSON.stringify(request)).then(function (raw) {
    return __nctScreenResult(raw).text;
  });
};
Object.defineProperties(__nctScreenMethods, {
  rows: {
    get: function () { return globalThis.__nctScreen.rows; },
    enumerable: true
  },
  cols: {
    get: function () { return globalThis.__nctScreen.cols; },
    enumerable: true
  },
  currentRow: {
    get: function () { return globalThis.__nctScreen.currentRow; },
    enumerable: true
  }
});
`
