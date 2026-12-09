package engine

// nctDialogPrelude installs the nct.dialog object. select, radio, and checkbox
// are convenience helpers built on dialog.form, matching upstream: the worker
// sends one form spec and the app renders and validates it. Confirmed values
// are unwrapped here so the script sees the documented JavaScript types.
const nctDialogPrelude = `
const __nctDialog = globalThis.nct.dialog || {};
function __nctDialogOptions(options) {
  if (!Array.isArray(options)) {
    throw new TypeError("dialog options must be an array");
  }
  return options.map(function (option) {
    if (typeof option === "string") {
      return { label: option, value: option };
    }
    if (option !== null && typeof option === "object" && !Array.isArray(option)) {
      return {
        label: option.label == null ? "" : String(option.label),
        value: option.value == null ? "" : String(option.value),
        description: option.description == null ? "" : String(option.description),
        disabled: Boolean(option.disabled)
      };
    }
    throw new TypeError("dialog option must be a string or object");
  });
}
function __nctDialogFormValue(spec) {
  return __nctCall("dialog.form", JSON.stringify(spec)).then(function (result) {
    if (result && typeof result === "object" && typeof result.value === "string") {
      return result.value;
    }
    return "";
  });
}
__nctDialog.alert = function (message) {
  return __nctCall("dialog.alert", JSON.stringify({
    message: message === undefined ? "" : String(message)
  })).then(function () {});
};
__nctDialog.confirm = function (message) {
  return __nctCall("dialog.confirm", JSON.stringify({
    message: message === undefined ? "" : String(message)
  })).then(function (value) { return Boolean(value); });
};
__nctDialog.prompt = function (message, defaultValue, options) {
  return __nctCall("dialog.prompt", JSON.stringify({
    message: message === undefined ? "" : String(message),
    defaultValue: defaultValue === undefined ? "" : String(defaultValue),
    sensitive: Boolean(options && options.sensitive === true)
  })).then(function (value) { return __nctStr(value); });
};
__nctDialog.form = function (spec) {
  return __nctCall("dialog.form", JSON.stringify(spec === undefined ? {} : spec)).then(function (result) {
    if (result && typeof result === "object" && !Array.isArray(result)) {
      return result;
    }
    return {};
  });
};
__nctDialog.select = function (message, options, defaultValue) {
  const field = {
    type: "select", name: "value",
    label: message == null ? "" : String(message),
    options: __nctDialogOptions(options)
  };
  if (defaultValue !== undefined && defaultValue !== null) {
    field.defaultValue = defaultValue;
  }
  return __nctDialogFormValue({
    message: message === undefined ? "" : String(message),
    fields: [field]
  });
};
__nctDialog.radio = function (message, options, defaultValue) {
  const field = {
    type: "radio", name: "value",
    label: message == null ? "" : String(message),
    options: __nctDialogOptions(options)
  };
  if (defaultValue !== undefined && defaultValue !== null) {
    field.defaultValue = defaultValue;
  }
  return __nctDialogFormValue({
    message: message === undefined ? "" : String(message),
    fields: [field]
  });
};
__nctDialog.checkbox = function (message, defaultChecked) {
  return __nctCall("dialog.form", JSON.stringify({
    message: message === undefined ? "" : String(message),
    fields: [{
      type: "checkbox", name: "value",
      label: message == null ? "" : String(message),
      defaultValue: Boolean(defaultChecked)
    }]
  })).then(function (result) {
    return Boolean(result && result.value);
  });
};
globalThis.nct.dialog = __nctDialog;
`
