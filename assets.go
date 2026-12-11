package jobhunt

import _ "embed"

// Embedded defaults allow the distributed binary to run `jobhunt init` and triage
// from any working directory without requiring the source repository on disk.

//go:embed config/profile.example.jsonc
var ProfileExampleJSONC []byte

//go:embed config/llm.example.jsonc
var LLMExampleJSONC []byte

//go:embed config/inbox.example.jsonc
var InboxExampleJSONC []byte

//go:embed prompts/triage.md
var DefaultTriagePrompt string

//go:embed schemas/job.schema.json
var JobSchemaJSON []byte
