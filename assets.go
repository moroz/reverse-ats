package jobhunt

import _ "embed"

// Embedded defaults allow the distributed binary to run `jobhunt init` and triage
// from any working directory without requiring the source repository on disk.

//go:embed config/profile.example.toml
var ProfileExampleTOML []byte

//go:embed config/llm.example.toml
var LLMExampleTOML []byte

//go:embed config/inbox.example.toml
var InboxExampleTOML []byte

//go:embed prompts/triage.md
var DefaultTriagePrompt string

//go:embed schemas/job.schema.json
var JobSchemaJSON []byte
