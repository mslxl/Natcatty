export interface SecurityReport {
  elements: number;
  attributes: number;
  blockedImages: number;
  blockedRequests: number;
}

let report: SecurityReport = {
  elements: 0,
  attributes: 0,
  blockedImages: 0,
  blockedRequests: 0,
};
const reportListeners = new Set<(value: SecurityReport) => void>();

function notifyReport(): void {
  for (const listener of reportListeners) {
    listener({ ...report });
  }
}

export function addSecurityReport(delta: Partial<SecurityReport>): void {
  report = {
    elements: report.elements + (delta.elements ?? 0),
    attributes: report.attributes + (delta.attributes ?? 0),
    blockedImages: report.blockedImages + (delta.blockedImages ?? 0),
    blockedRequests: report.blockedRequests + (delta.blockedRequests ?? 0),
  };
  notifyReport();
}

export function securityReportSnapshot(): SecurityReport {
  return { ...report };
}

export function subscribeSecurityReport(
  listener: (value: SecurityReport) => void,
): () => void {
  reportListeners.add(listener);
  listener({ ...report });
  return () => reportListeners.delete(listener);
}

export function resetSecurityReport(): void {
  report = { elements: 0, attributes: 0, blockedImages: 0, blockedRequests: 0 };
  notifyReport();
}

export function recordBlockedImage(): void {
  addSecurityReport({ blockedImages: 1 });
}

export function recordSecurityPolicyViolation(): void {
  addSecurityReport({ blockedRequests: 1 });
}
