package session

import "encoding/json"

// Sandbox separates the configured policy, observed execution, and request
// for more access. A nil request means the arguments could not establish it.
type Sandbox struct {
	Policy              string           `json:"policy,omitempty"`
	Execution           SandboxExecution `json:"execution"`
	EscalationRequested *bool            `json:"escalation_requested"`
}

// SandboxExecution describes where a command ran, independently of policy.
type SandboxExecution string

// Recorded execution states.
const (
	SandboxInside  SandboxExecution = "inside"
	SandboxOutside SandboxExecution = "outside"
	SandboxUnknown SandboxExecution = "unknown"
)

type claudeCalls map[string]claudeCall

type claudeCall struct {
	name     string
	sandbox  *Sandbox
	observed bool
}

// Keep each result's own flag. The call carries the consensus of its
// recorded flags, so conflicting results leave execution unknown.
func (calls claudeCalls) resultSandbox(id string, flag json.RawMessage) *Sandbox {
	call, linked := calls[id]
	if linked && call.sandbox == nil {
		return nil
	}
	result := &Sandbox{Execution: SandboxUnknown}
	switch string(flag) {
	case "true":
		result.Execution = SandboxInside
	case "false":
		result.Execution = SandboxOutside
	}
	if !linked {
		if result.Execution == SandboxUnknown {
			return nil
		}
		return result
	}
	result.EscalationRequested = call.sandbox.EscalationRequested
	if result.Execution != SandboxUnknown {
		if !call.observed {
			call.sandbox.Execution = result.Execution
			call.observed = true
			calls[id] = call
		} else if call.sandbox.Execution != result.Execution {
			call.sandbox.Execution = SandboxUnknown
		}
	}
	return result
}

func claudeSandbox(input json.RawMessage) *Sandbox {
	s := &Sandbox{Execution: SandboxUnknown}
	var args struct {
		Command string          `json:"command"`
		Disable json.RawMessage `json:"dangerouslyDisableSandbox"`
	}
	if json.Unmarshal(input, &args) == nil && args.Command != "" {
		switch string(args.Disable) {
		case "", "false":
			s.EscalationRequested = new(false)
		case "true":
			s.EscalationRequested = new(true)
		}
	}
	return s
}

func codexSandbox(name string, input recordedString, policy string) *Sandbox {
	switch name {
	case "exec":
		return scriptSandbox(input.String(), policy)
	case "exec_command", "shell", "shell_command":
		s := &Sandbox{Policy: policy, Execution: SandboxUnknown}
		var args struct {
			Permissions json.RawMessage `json:"sandbox_permissions"`
			Escalate    json.RawMessage `json:"with_escalated_permissions"`
			Command     json.RawMessage `json:"command"`
			Cmd         string          `json:"cmd"`
		}
		if json.Unmarshal([]byte(input.String()), &args) == nil && (args.Command != nil || args.Cmd != "") {
			switch string(args.Permissions) {
			case `"require_escalated"`:
				s.EscalationRequested = new(true)
			case "", `"use_default"`:
				switch string(args.Escalate) {
				case "", "false":
					s.EscalationRequested = new(false)
				case "true":
					s.EscalationRequested = new(true)
				}
			}
		}
		return s
	}
	return nil
}
