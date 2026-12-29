package loop

import (
	"encoding/json"
	"errors"
	"fmt"
)

// result is what an agent answers with.
type result interface{ valid() error }

var implementationSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "summary": {"type": "string", "description": "What was changed and how it was verified"},
    "question": {"type": "string", "description": "Only when blocked: what the human must clarify"}
  },
  "required": ["status", "summary"],
  "additionalProperties": false
}`)

var reviewSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "approved": {"type": "boolean"},
    "findings": {"type": "string", "description": "Markdown list of blocking issues; empty when approved"},
    "verification": {"type": "string", "description": "Exact commands you ran yourself and their results"}
  },
  "required": ["approved", "findings", "verification"],
  "additionalProperties": false
}`)

type implementation struct {
	Status   string
	Summary  string
	Question string
}

func (i *implementation) valid() error {
	if i.Status != "done" && i.Status != "blocked" {
		return fmt.Errorf("status is %q", i.Status)
	}
	return nil
}

type review struct {
	Approved     *bool
	Findings     string
	Verification string
}

func (r *review) valid() error {
	if r.Approved == nil {
		return errors.New("approved is missing")
	}
	return nil
}
