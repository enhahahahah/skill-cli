# Readable output and an actionable tool error

Build the updated CLI and restart the demo server to register the new tool:

```powershell
go build -o bin/skill-cli.exe ./cmd/skill-cli
go run ./examples/demo-server --listen 127.0.0.1:8080
```

In a second terminal:

```powershell
$cli = ".\bin\skill-cli.exe"
$cfg = "examples/demo.json"
& $cli --pretty --config $cfg list
& $cli --pretty --config $cfg list --tools --limit 0
& $cli --pretty --config $cfg list demo --limit 0
& $cli --pretty --config $cfg describe demo.number_string
```

`--pretty` indents the same JSON envelope; compact JSON stays the default for agent token efficiency. `list` lists providers without connections. `list --tools` connects and collects operations across all providers, sorted by ID; `list demo` selects one provider. `--limit 0` enumerates all; use `--best-effort` with `list --tools` for explicit completeness/failure information.

## Invalid format, then correction

`demo.fail` always reports an execution error. The new `demo.number_string` reports an error for invalid formatting and succeeds after correction. Its input schema requires a string, while its handler enforces 1-128 ASCII digits. There are no side effects.

```powershell
# Intended number: 1,234. This formatting fails.
'{"value":"1,234"}' | & $cli --pretty --config $cfg call demo.number_string --args -
$LASTEXITCODE # 1
```

The output contains:

```json
{
  "ok": false,
  "data": {
    "content": [
      {
        "type": "text",
        "text": "value must be a string of 1-128 ASCII digits (0-9). No operation was performed; see structuredContent.error for the correction."
      }
    ],
    "structuredContent": {
      "error": {
        "code": "INVALID_NUMBER_STRING",
        "field": "value",
        "message": "value must be a JSON string containing 1-128 ASCII digits (0-9), without commas, signs, spaces or decimals.",
        "expected": "^[0-9]{1,128}$",
        "example": {"value": "1234"},
        "hint": "For the number 1,234, send {\"value\":\"1234\"}; keep the intended numeric value. No operation was performed.",
        "sideEffects": false
      }
    },
    "isError": true
  },
  "error": "MCP tool reported an execution error; inspect data.structuredContent or data.content",
  "code": "TOOL_ERROR",
  "hint": "Inspect the provider error details and correct the request; do not blindly replay a mutation."
}
```

An agent can identify the bad field and rule, preserve the intended numeric value, and make a new corrected call:

```powershell
'{"value":"1234"}' | & $cli --pretty --config $cfg call demo.number_string --args -
$LASTEXITCODE # 0
```

The success result includes `data.structuredContent: {"accepted":true,"value":"1234"}`. Passing the JSON number `1234` rather than the string `"1234"` fails schema/type checking; decimals such as `"1.2"` also fail. Do not round or otherwise change a user's intended value merely to satisfy the tool.

The compiled test verifies the invalid call, structured error, corrected call, wrong JSON type, decimal rejection and gateway error preservation. This is a deterministic correction demonstration, not a measured LLM recovery benchmark. The CLI itself does not decide the correction or automatically repeat the call.
