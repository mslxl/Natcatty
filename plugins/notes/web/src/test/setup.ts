const nodeNameDescriptor =
  typeof Node === "undefined" || typeof document === "undefined"
    ? undefined
    : Object.getOwnPropertyDescriptor(Node.prototype, "nodeName");

if (nodeNameDescriptor?.get && nodeNameDescriptor.get.call(document.createElement("p")) === "") {
  Object.defineProperty(Node.prototype, "nodeName", {
    configurable: true,
    get(this: Node): string {
      switch (this.nodeType) {
        case 1:
          return (this as Element).tagName;
        case 3:
          return "#text";
        case 4:
          return "#cdata-section";
        case 7:
          return "#processing-instruction";
        case 8:
          return "#comment";
        case 9:
          return "#document";
        case 10:
          return (this as DocumentType).name;
        case 11:
          return "#document-fragment";
        default:
          return "";
      }
    },
  });
}
