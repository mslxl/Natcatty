package mcp

import "testing"

func TestTypedResourcesErrorsUseStableCodes(t *testing.T) {
	if got := string(CodeNotFound); got != "mcp_not_found" {
		t.Fatalf("CodeNotFound = %q, want mcp_not_found", got)
	}
	if got := string(CodeConflict); got != "mcp_conflict" {
		t.Fatalf("CodeConflict = %q, want mcp_conflict", got)
	}
}

func TestResourcesErrorsRenderInTheSharedResult(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		code    ErrorCode
		message string
		tool    string
	}{
		{
			name:    "not found",
			err:     NotFoundError("scripts_get", `Script "missing" was not found.`),
			code:    CodeNotFound,
			message: `Script "missing" was not found.`,
			tool:    "scripts_get",
		},
		{
			name:    "conflict",
			err:     ConflictError("scripts_run_stop", `Script run "run-1" is not active.`),
			code:    CodeConflict,
			message: `Script run "run-1" is not active.`,
			tool:    "scripts_run_stop",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := Result(tc.err)
			if result["ok"] != false {
				t.Fatalf("ok = %v, want false", result["ok"])
			}
			if result["code"] != string(tc.code) {
				t.Fatalf("code = %v, want %q", result["code"], tc.code)
			}
			if result["error"] != tc.message {
				t.Fatalf("error = %v, want %q", result["error"], tc.message)
			}
			if result["tool"] != tc.tool {
				t.Fatalf("tool = %v, want %q", result["tool"], tc.tool)
			}
		})
	}
}
