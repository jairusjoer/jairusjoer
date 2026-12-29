package tracker

// The shapes of the answers. Every one has an error, empty on success.
const (
	changeSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["number", "url", "head", "sourceRepo"],
  "properties": {
    "number": {"type": "integer"},
    "url": {"type": "string"},
    "head": {"type": "string"},
    "sourceRepo": {"type": "string", "description": "full path of the repository the source branch is in"}
  }
}`

	pollSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["user", "issues", "watched", "error"],
  "properties": {
    "user": {"type": "string", "description": "username (login handle), not display name"},
    "issues": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["repo", "number", "title", "url", "closed", "assignees", "labels", "comments"],
        "properties": {
          "repo": {"type": "string"},
          "number": {"type": "integer"},
          "title": {"type": "string"},
          "url": {"type": "string"},
          "closed": {"type": "boolean"},
          "assignees": {"type": "array", "items": {"type": "string", "description": "username (login handle)"}},
          "labels": {"type": "array", "items": {"type": "string"}},
          "change": ` + changeSchema + `,
          "comments": {
            "type": "array",
            "items": {
              "type": "object",
              "additionalProperties": false,
              "required": ["own", "createdAt", "body"],
              "properties": {
                "own": {"type": "boolean"},
                "createdAt": {"type": "string"},
                "body": {"type": "string"}
              }
            }
          }
        }
      }
    },
    "watched": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["repo", "number", "closed", "assignees", "labels"],
        "properties": {
          "repo": {"type": "string"},
          "number": {"type": "integer"},
          "closed": {"type": "boolean"},
          "assignees": {"type": "array", "items": {"type": "string", "description": "username (login handle)"}},
          "labels": {"type": "array", "items": {"type": "string"}}
        }
      }
    },
    "error": {"type": "string"}
  }
}`

	lookSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["title", "body", "cloneUrls", "defaultBranch", "mergedHead", "comments", "error"],
  "properties": {
    "title": {"type": "string"},
    "body": {"type": "string"},
    "cloneUrls": {"type": "array", "items": {"type": "string"}},
    "defaultBranch": {"type": "string"},
    "mergedHead": {"type": "string"},
    "change": ` + changeSchema + `,
    "comments": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["author", "own", "createdAt", "body", "where"],
        "properties": {
          "author": {"type": "string"},
          "own": {"type": "boolean"},
          "createdAt": {"type": "string"},
          "body": {"type": "string"},
          "where": {"type": "string"}
        }
      }
    },
    "error": {"type": "string"}
  }
}`

	openSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["error"],
  "properties": {"change": ` + changeSchema + `, "error": {"type": "string"}}
}`

	ciSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["state", "logs", "error"],
  "properties": {
    "state": {"type": "string", "enum": ["none", "running", "passed", "failed", "blocked"]},
    "logs": {"type": "string"},
    "error": {"type": "string"}
  }
}`

	doneSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["error"],
  "properties": {"error": {"type": "string"}}
}`
)
