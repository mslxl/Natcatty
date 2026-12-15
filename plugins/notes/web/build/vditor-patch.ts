import type { Plugin } from "vite";

function replaceOnce(source: string, before: string, after: string, label: string): string {
  const count = source.split(before).length - 1;
  if (count !== 1) {
    throw new Error(`Vditor patch anchor ${label} occurred ${count} times`);
  }
  return source.replace(before, after);
}

function replaceCodeRenderer(source: string): string {
  const start = source.indexOf("var processCodeRender = function (previewPanel, vditor) {");
  const endMarker = "// EXTERNAL MODULE: ./src/ts/util/selection.ts";
  const end = source.indexOf(endMarker, start);
  if (start < 0 || end < 0) {
    throw new Error("Vditor patch anchor processCodeRender was not found");
  }
  return `${source.slice(0, start)}var processCodeRender = function (previewPanel, vditor) {
    if (!previewPanel) {
        return;
    }
    if (previewPanel.parentElement.getAttribute("data-type") === "html-block") {
        previewPanel.setAttribute("data-render", "1");
        return;
    }
    var language = previewPanel.firstElementChild.className.replace("language-", "");
    if (language === "mermaid") {
        (0,mermaidRender/* mermaidRender */.i)(previewPanel, vditor.options.cdn, vditor.options.theme);
    }
    else if (language === "math") {
        (0,mathRender/* mathRender */.H)(previewPanel, { cdn: vditor.options.cdn, math: vditor.options.preview.math });
    }
    else {
        (0,highlightRender/* highlightRender */.s)(Object.assign({}, vditor.options.preview.hljs), previewPanel, vditor.options.cdn);
        (0,codeRender/* codeRender */.O)(previewPanel, vditor.options.preview.hljs);
    }
    previewPanel.setAttribute("data-render", "1");
};

${source.slice(end)}`;
}

export function vditorPatch(): Plugin {
  let patched = false;
  return {
    name: "natcatty-vditor-patch",
    enforce: "pre",
    transform(source, id) {
      if (!id.replaceAll("\\", "/").endsWith("/node_modules/vditor/dist/index.js")) {
        return null;
      }
      patched = true;
      let output = source;

      output = replaceOnce(
        output,
        'Constants.CDN = "https://unpkg.com/vditor@".concat("4.0.1")',
        'Constants.CDN = globalThis.__natcattyVditorCDN || "vditor"',
        "local CDN fallback",
      );
      output = replaceOnce(
        output,
        "var mergeOptions = function (options) {",
        `var mergeOptions = function (options) {
    options = options || {};
    if (options.cdn !== undefined && options.cdn === "") {
        throw new Error("Vditor CDN must not be empty");
    }
    var __natcattyCdn = new URL(options.cdn || constants/* Constants.CDN */.g.CDN, document.baseURI);
    var __natcattyBase = new URL(document.baseURI);
    if (!__natcattyCdn.href || __natcattyCdn.protocol !== __natcattyBase.protocol || __natcattyCdn.host !== __natcattyBase.host) {
        throw new Error("Vditor CDN must be same-origin");
    }`,
        "CDN same-origin guard",
      );
      output = replaceOnce(
        output,
        "https://unpkg.com/vditor/dist/images/logo.png",
        "data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E",
        "about logo",
      );
      output = replaceCodeRenderer(output);
      output = replaceOnce(
        output,
        'securityLevel: "loose",',
        'securityLevel: "strict",\n            maxTextSize: 50000,\n            maxEdges: 500,',
        "Mermaid security level",
      );
      output = replaceOnce(
        output,
        "            flowchart: {\n                htmlLabels: true,\n                useMaxWidth: !0\n            },",
        "            flowchart: {\n                htmlLabels: false,\n                useMaxWidth: !0\n            },",
        "Mermaid HTML labels",
      );
      output = replaceOnce(
        output,
        `        render: {
            media: {
                enable: true,
            }
        },`,
        `        render: {
            media: {
                enable: false,
            }
        },`,
        "media renderer default",
      );
      output = replaceOnce(
        output,
        `                render: {
                    media: {
                        enable: true,
                    }
                }`,
        `                render: {
                    media: {
                        enable: false,
                    }
                }`,
        "preview media renderer default",
      );
      output = replaceOnce(
        output,
        `                    var math = (0,_util_code160to32__WEBPACK_IMPORTED_MODULE_4__/* .code160to32 */ .X)(_adapterRender__WEBPACK_IMPORTED_MODULE_1__.mathRenderAdapter.getCode(mathElement));
                    mathElement.setAttribute("data-math", math);
                    try {`,
        `                    var math = (0,_util_code160to32__WEBPACK_IMPORTED_MODULE_4__/* .code160to32 */ .X)(_adapterRender__WEBPACK_IMPORTED_MODULE_1__.mathRenderAdapter.getCode(mathElement));
                    mathElement.setAttribute("data-math", math);
                    if (math.length > 8192) {
                        mathElement.textContent = math;
                        mathElement.className = "language-math vditor-reset--error";
                        return;
                    }
                    try {`,
        "KaTeX formula size cap",
      );
      output = replaceOnce(
        output,
        `                        mathElement.innerHTML = katex.renderToString(math, {
                            displayMode: mathElement.tagName === "DIV",
                            output: "html",
                            macros: options.math.macros,
                        });`,
        `                        var renderedMath = katex.renderToString(math, {
                            displayMode: mathElement.tagName === "DIV",
                            output: "html",
                            macros: options.math.macros,
                            trust: false,
                            strict: "ignore",
                            throwOnError: false,
                            maxExpand: 1000,
                            maxSize: 50,
                        });
                        mathElement.innerHTML = globalThis.__natcattySanitizeKatexHTML
                            ? globalThis.__natcattySanitizeKatexHTML(renderedMath)
                            : renderedMath;`,
        "KaTeX options",
      );
      output = replaceOnce(
        output,
        "                        mathElement.innerHTML = e.message;",
        "                        mathElement.textContent = e.message;",
        "KaTeX error text",
      );
      output = replaceOnce(
        output,
        "                        item.innerHTML = mermaidData.svg;",
        "                        item.innerHTML = globalThis.__natcattySanitizeMermaidSVG\n                            ? globalThis.__natcattySanitizeMermaidSVG(mermaidData.svg)\n                            : mermaidData.svg;",
        "Mermaid SVG sanitizer",
      );
      output = replaceOnce(
        output,
        `                        errorElement = document.querySelector("#" + id);
                        item.innerHTML = "".concat(errorElement.outerHTML, "<br>\\n<div style=\\"text-align: left\\"><small>").concat(e_1.message.replace(/\\n/, "<br>"), "</small></div>");
                        errorElement.parentElement.remove();`,
        `                        errorElement = document.querySelector("#" + id);
                        item.replaceChildren();
                        item.textContent = e_1.message;
                        if (errorElement && errorElement.parentElement) {
                            errorElement.parentElement.remove();
                        }`,
        "Mermaid error text",
      );
      output = replaceOnce(
        output,
        `                (0,SMILESRender/* SMILESRender */.J)(previewElement, mergedOptions.cdn, mergedOptions.mode);
                (0,markmapRender/* markmapRender */.K)(previewElement, mergedOptions.cdn);
                (0,flowchartRender/* flowchartRender */.P)(previewElement, mergedOptions.cdn);
                (0,graphvizRender/* graphvizRender */.v)(previewElement, mergedOptions.cdn);
                (0,wavedromRender/* wavedromRender */.F)(previewElement, mergedOptions.cdn);
                (0,chartRender/* chartRender */.p)(previewElement, mergedOptions.cdn, mergedOptions.mode);
                (0,mindmapRender/* mindmapRender */.P)(previewElement, mergedOptions.cdn, mergedOptions.mode);
                (0,plantumlRender/* plantumlRender */.B)(previewElement, mergedOptions.cdn);
                (0,abcRender/* abcRender */.Q)(previewElement, mergedOptions.cdn);
                if (mergedOptions.render.media.enable) {
                    (0,mediaRender/* mediaRender */.Y)(previewElement);
                }`,
        "",
        "disabled preview renderers",
      );
      output = replaceOnce(
        output,
        `        (0,mermaidRender/* mermaidRender */.i)(vditor.preview.previewElement, vditor.options.cdn, vditor.options.theme);
        (0,markmapRender/* markmapRender */.K)(vditor.preview.previewElement, vditor.options.cdn);
        (0,SMILESRender/* SMILESRender */.J)(vditor.preview.previewElement, vditor.options.cdn, vditor.options.theme);
        (0,flowchartRender/* flowchartRender */.P)(vditor.preview.previewElement, vditor.options.cdn);
        (0,graphvizRender/* graphvizRender */.v)(vditor.preview.previewElement, vditor.options.cdn);
        (0,wavedromRender/* wavedromRender */.F)(vditor.preview.previewElement, vditor.options.cdn);
        (0,chartRender/* chartRender */.p)(vditor.preview.previewElement, vditor.options.cdn, vditor.options.theme);
        (0,mindmapRender/* mindmapRender */.P)(vditor.preview.previewElement, vditor.options.cdn, vditor.options.theme);
        (0,plantumlRender/* plantumlRender */.B)(vditor.preview.previewElement, vditor.options.cdn);
        (0,abcRender/* abcRender */.Q)(vditor.preview.previewElement, vditor.options.cdn);
        if (vditor.options.preview.render.media.enable) {
            (0,mediaRender/* mediaRender */.Y)(vditor.preview.previewElement);
        }`,
        "        (0,mermaidRender/* mermaidRender */.i)(vditor.preview.previewElement, vditor.options.cdn, vditor.options.theme);",
        "disabled afterRender renderers",
      );
      output = replaceOnce(
        output,
        `    lute.SetSup(options.sup);
    lute.SetSub(options.sub);
    return lute;`,
        `    lute.SetSup(options.sup);
    lute.SetSub(options.sub);
    if (globalThis.__natcattyWrapLute) {
        globalThis.__natcattyWrapLute(lute);
    }
    return lute;`,
        "Lute wrapping hook",
      );
      output = replaceOnce(
        output,
        "(0,selection/* insertHTML */.oC)(Lute.Sanitize(vditor.lute.Md2VditorIRDOM(textPlain)), vditor);",
        "(0,selection/* insertHTML */.oC)(globalThis.__natcattySanitizeVditorIRDOM ? globalThis.__natcattySanitizeVditorIRDOM(vditor.lute.Md2VditorIRDOM(textPlain)) : vditor.lute.Md2VditorIRDOM(textPlain), vditor);",
        "paste sanitizer",
      );
      output = replaceOnce(
        output,
        String.raw`        divElement.innerHTML = "<span aria-label=\"".concat(((_a = window.VditorI18n) === null || _a === void 0 ? void 0 : _a.copy) || "复制", "\"\nonmouseover=\"this.setAttribute('aria-label', '").concat(((_b = window.VditorI18n) === null || _b === void 0 ? void 0 : _b.copy) || "复制", "')\"\nclass=\"vditor-tooltipped vditor-tooltipped__w\"\nonclick=\"event.stopPropagation();this.previousElementSibling.select();document.execCommand('copy');this.setAttribute('aria-label', '").concat(((_c = window.VditorI18n) === null || _c === void 0 ? void 0 : _c.copied) || "已复制", "');this.previousElementSibling.blur()\">").concat(iconHTML, "</span>");`,
        `        var vditorCopyLabel = (window.VditorI18n && window.VditorI18n.copy) || "复制";
        var vditorCopiedLabel = (window.VditorI18n && window.VditorI18n.copied) || "已复制";
        divElement.innerHTML = "<span aria-label=\\"" + vditorCopyLabel + "\\" class=\\"vditor-tooltipped vditor-tooltipped__w\\">" + iconHTML + "</span>";
        var vditorCopyButton = divElement.querySelector(".vditor-tooltipped");
        if (vditorCopyButton) {
            vditorCopyButton.addEventListener("mouseover", function () {
                vditorCopyButton.setAttribute("aria-label", vditorCopyLabel);
            });
            vditorCopyButton.addEventListener("click", function (event) {
                event.stopPropagation();
                var vditorCopyTextarea = vditorCopyButton.previousElementSibling;
                vditorCopyTextarea.select();
                document.execCommand("copy");
                vditorCopyButton.setAttribute("aria-label", vditorCopiedLabel);
                vditorCopyTextarea.blur();
            });
        }`,
        "code copy event handlers",
      );
      output = replaceOnce(
        output,
        String.raw`    document.body.insertAdjacentHTML("beforeend", "<div class=\"vditor vditor-img".concat(theme === "dark" ? " vditor--dark" : "", "\">\n    <div class=\"vditor-img__bar\">\n      <span class=\"vditor-img__btn\" data-deg=\"0\">\n        <svg><use xlink:href=\"#vditor-icon-redo\"></use></svg>\n        ").concat(window.VditorI18n.spin, "\n      </span>\n      <span class=\"vditor-img__btn\"  onclick=\"this.parentElement.parentElement.outerHTML = '';document.body.style.overflow = ''\">\n        X &nbsp;").concat(window.VditorI18n.close, "\n      </span>\n    </div>\n    <div class=\"vditor-img__img\" onclick=\"this.parentElement.outerHTML = '';document.body.style.overflow = ''\">\n      <img style=\"width: ").concat(oldImgElement.width, "px;height:").concat(oldImgElement.height, "px;transform: translate3d(").concat(oldImgRect.left, "px, ").concat(oldImgRect.top - height, "px, 0)\" src=\"").concat(oldImgElement.getAttribute("src"), "\">\n    </div>\n</div>"));`,
        String.raw`    document.body.insertAdjacentHTML("beforeend", "<div class=\"vditor vditor-img".concat(theme === "dark" ? " vditor--dark" : "", "\">\n    <div class=\"vditor-img__bar\">\n      <span class=\"vditor-img__btn\" data-deg=\"0\">\n        <svg><use xlink:href=\"#vditor-icon-redo\"></use></svg>\n        ").concat(window.VditorI18n.spin, "\n      </span>\n      <span class=\"vditor-img__btn\" data-close=\"1\">\n        X &nbsp;").concat(window.VditorI18n.close, "\n      </span>\n    </div>\n    <div class=\"vditor-img__img\">\n      <img style=\"width: ").concat(oldImgElement.width, "px;height:").concat(oldImgElement.height, "px;transform: translate3d(").concat(oldImgRect.left, "px, ").concat(oldImgRect.top - height, "px, 0)\" src=\"").concat(oldImgElement.getAttribute("src"), "\">\n    </div>\n</div>"));
    document.querySelectorAll(".vditor-img__btn[data-close], .vditor-img__img").forEach(function (element) {
        element.addEventListener("click", function () {
            var overlay = document.querySelector(".vditor-img");
            if (overlay) {
                overlay.remove();
            }
            document.body.style.overflow = "";
        });
    });`,
        "image preview event handlers",
      );
      if (!output.includes("vditor.lute.SpinVditorIRDOM(")) {
        throw new Error("Vditor patch anchor SpinVditorIRDOM was not found");
      }
      output = output.replaceAll(
        "vditor.lute.SpinVditorIRDOM(",
        "globalThis.__natcattySpinVditorIrDOM(vditor.lute, ",
      );

      return { code: output, map: null };
    },
    buildEnd() {
      if (!patched) {
        this.error("Vditor patch transform did not run");
      }
    },
  };
}
