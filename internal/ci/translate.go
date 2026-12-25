package ci

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// knownToolchains are the language/build tools the default CI base image
// deliberately omits (see ci/Dockerfile — scope is isolation, not toolchains).
// A run: step invoking one of these on the default image fails at run time with
// "<tool>: not found"; ToolchainHints surfaces that at authoring time instead.
var knownToolchains = map[string]bool{
	"go": true, "gofmt": true, "node": true, "npm": true, "npx": true,
	"yarn": true, "pnpm": true, "python": true, "python3": true, "pip": true,
	"pip3": true, "cargo": true, "rustc": true, "java": true, "javac": true,
	"mvn": true, "gradle": true, "ruby": true, "bundle": true, "dotnet": true,
	"deno": true, "bun": true, "make": true, "cmake": true, "gcc": true,
	"g++": true, "clang": true, "tsc": true,
}

// ToolchainHint flags a job whose run: steps invoke a toolchain the default CI
// image lacks while the job pins no image: of its own. Tool is the first such
// toolchain found, for the warning message.
type ToolchainHint struct {
	Job  string
	Tool string
}

// ToolchainHints inspects a (validated) pipeline for a common authoring
// footgun: a job that runs a language/build tool (go, npm, …) but relies on the
// default CI image, which is toolchain-free by design — so it only fails once
// running. A job that pins its own image: is assumed to carry what it needs and
// is skipped (we can't probe an arbitrary image, and an explicit choice is
// likely deliberate). Hints come back in job-name order.
func ToolchainHints(p Pipeline) []ToolchainHint {
	var hints []ToolchainHint
	for _, name := range p.JobNames() {
		job := p.Jobs[name]
		if job.Image != "" {
			continue
		}
		if tool := firstToolchainUsed(job); tool != "" {
			hints = append(hints, ToolchainHint{Job: name, Tool: tool})
		}
	}
	return hints
}

// firstToolchainUsed returns the first known-toolchain command word across a
// job's run: steps, or "". It tokenizes on whitespace and matches whole words,
// so `cd web && npm ci` finds "npm" but a quoted "go to it" does not match "go".
func firstToolchainUsed(job Job) string {
	for i := range job.Steps {
		cmd, isRun, err := inspectStep(&job.Steps[i])
		if err != nil || !isRun {
			continue
		}
		for tok := range strings.FieldsSeq(cmd) {
			if knownToolchains[tok] {
				return tok
			}
		}
	}
	return ""
}

// StepMeta is one job step's action and display Label — the same pair
// TranslateJobPlan bakes into that step's provision `name:` field, and what
// the runner uses to synthesize step.started events in execution order
// (see docs/ops-provisioning.md's CI-runner section: provision's --json
// stream reports a step only once it has finished — there is no separate
// "step started" line — so the runner pre-declares each step's start from
// the plan it already built, in the order `apply` guarantees: a job's steps
// run strictly sequentially, so step N finishing means step N+1 is starting).
type StepMeta struct {
	Action string
	Label  string
}

// JobStepMeta returns each step's action/Label pair, in order. Shares
// classifyStep with TranslateJobPlan so the two can't drift — same
// classification, two different projections of it.
func JobStepMeta(job Job) ([]StepMeta, error) {
	out := make([]StepMeta, 0, len(job.Steps))
	for i := range job.Steps {
		rs, err := classifyStep(&job.Steps[i])
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i, err)
		}
		out = append(out, StepMeta{Action: rs.action, Label: rs.label})
	}
	return out, nil
}

// TranslateJobPlan renders a job's steps as one provision plan document — a
// top-level YAML sequence (provision spec §3: a plan file's root is a
// sequence; a component's is a mapping, which `apply`/`plan` would reject
// here). `run:` sugar becomes a provision shell step; any other raw step
// passes through untouched as provision-native syntax.
func TranslateJobPlan(job Job) ([]byte, error) {
	steps := make([]*yaml.Node, 0, len(job.Steps))
	for i := range job.Steps {
		rs, err := classifyStep(&job.Steps[i])
		if err != nil {
			return nil, fmt.Errorf("step %d: %w", i, err)
		}
		steps = append(steps, rs.node)
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: steps}
	return yaml.Marshal(seq)
}

// rewrittenStep is one step's translation result: the provision-shaped node
// ready to marshal, plus the action/label pair JobStepMeta and
// TranslateJobPlan both need.
type rewrittenStep struct {
	node   *yaml.Node
	action string
	label  string
}

// classifyStep renders one codefort.yml step into a rewrittenStep: `run:`
// sugar becomes a shell step, anything else passes through unchanged.
func classifyStep(node *yaml.Node) (rewrittenStep, error) {
	n := node
	if n.Kind == yaml.DocumentNode && len(n.Content) == 1 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode || len(n.Content) == 0 {
		return rewrittenStep{}, fmt.Errorf("step must be a non-empty mapping (got %s)", kindName(n.Kind))
	}

	if runCmd, isRun, err := inspectStep(node); err != nil {
		return rewrittenStep{}, err
	} else if isRun {
		return rewrittenStep{node: shellNode(runCmd), action: "shell", label: runCmd}, nil
	}

	key := n.Content[0].Value
	return rewrittenStep{node: node, action: key, label: key}, nil
}

// shellNode builds a provision shell step: `{name, shell, changed_when:
// "false"}`. changed_when is required: a bare shell step with no
// idempotency gate reports `changed: unknown` and fails `validate --strict`
// (spec §6.1) — every CI step is exit-code-is-the-contract, not a state
// change (matches #410's own tasks/*.yml idiom).
func shellNode(cmd string) *yaml.Node {
	return mapNode(
		scalar("name"), scalar(cmd),
		scalar("shell"), scalar(cmd),
		scalar("changed_when"), scalar("false"),
	)
}

func scalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

func mapNode(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}

// inspectStep classifies a step node. It returns (cmd, true, nil) for `run:`
// sugar, ("", false, nil) for a raw step to pass through, and an error for a
// malformed step. Shared by Validate and classifyStep so both agree on what a
// well-formed step is.
func inspectStep(node *yaml.Node) (runCmd string, isRun bool, err error) {
	// A document-level node wraps its real content; unwrap it.
	if node.Kind == yaml.DocumentNode && len(node.Content) == 1 {
		node = node.Content[0]
	}
	if node.Kind != yaml.MappingNode {
		return "", false, fmt.Errorf("step must be a mapping (got %s)", kindName(node.Kind))
	}
	if len(node.Content) == 0 {
		return "", false, fmt.Errorf("step is empty")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Value != "run" {
			continue
		}
		if len(node.Content) != 2 {
			return "", false, fmt.Errorf("`run` cannot be combined with other keys")
		}
		val := node.Content[i+1]
		if val.Kind != yaml.ScalarNode || val.Value == "" {
			return "", false, fmt.Errorf("`run` must be a non-empty command string")
		}
		return val.Value, true, nil
	}
	return "", false, rejectMooncakeShape(node)
}

// rejectMooncakeShape fails a step written in one of mooncake's shapes, which
// provision would otherwise reject mid-run with no hint of the fix.
func rejectMooncakeShape(node *yaml.Node) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, val := node.Content[i].Value, node.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		switch {
		case key == "shell":
			return fmt.Errorf("`shell: {cmd: ...}` is mooncake's shape; use `run: \"<cmd>\"` or `shell: \"<cmd>\"`")
		case key == "cmd":
			return fmt.Errorf("`cmd: {argv: [...]}` is mooncake's shape; use `cmd: [...]`")
		case key == "assert" && hasKey(val, "http"):
			return fmt.Errorf("`assert: {http: ...}` is mooncake's shape; use `run: curl -sf <url> | grep -q <text>`")
		}
	}
	return nil
}

func hasKey(m *yaml.Node, key string) bool {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return true
		}
	}
	return false
}

func kindName(k yaml.Kind) string {
	switch k {
	case yaml.ScalarNode:
		return "scalar"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.MappingNode:
		return "mapping"
	case yaml.DocumentNode:
		return "document"
	case yaml.AliasNode:
		return "alias"
	default:
		return "unknown"
	}
}
