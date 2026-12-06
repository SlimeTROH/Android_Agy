package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
)

// NewPlanData normalizes a checklist shared by the live and history adapters.
func NewPlanData(steps []PlanStep) PlanData {
	plan := PlanData{Steps: make([]PlanStep, 0, len(steps))}
	for _, step := range steps {
		switch strings.ToLower(strings.TrimSpace(step.Status)) {
		case "completed", "done":
			step.Status = "done"
		case "running", "in_progress":
			step.Status = "in_progress"
		case "error", "failed":
			step.Status = "failed"
		case "canceled", "cancelled", "skipped":
			step.Status = "skipped"
		default:
			step.Status = "pending"
		}
		plan.Steps = append(plan.Steps, step)
	}
	return plan
}

func (p PlanData) Status() string {
	for _, step := range p.Steps {
		if step.Status == "pending" || step.Status == "in_progress" {
			return "in_progress"
		}
	}
	return "completed"
}

// ParsePlanUpdateArgs accepts both native arrays and string-encoded arrays.
func ParsePlanUpdateArgs(raw json.RawMessage) (PlanData, bool) {
	var args struct {
		Steps json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return PlanData{}, false
	}
	content := bytes.TrimSpace(args.Steps)
	if len(content) != 0 && content[0] == '"' {
		var encoded string
		if err := json.Unmarshal(content, &encoded); err != nil {
			return PlanData{}, false
		}
		content = bytes.TrimSpace([]byte(encoded))
	}
	var steps []PlanStep
	if len(content) == 0 || content[0] != '[' || json.Unmarshal(content, &steps) != nil {
		return PlanData{}, false
	}
	return NewPlanData(steps), true
}
