package ai

import "strings"

// Prompt templates for AI actions. Each template takes the note content
// (and optionally a selection) and produces a chat prompt.

// Polish improves grammar, flow, and clarity while preserving meaning.
const Polish = `You are a careful editor. Improve the grammar, flow, and clarity of the following text while preserving its meaning and tone. Do not add unrelated content. Return only the edited text, with no preamble or explanation.

Text:
{{TEXT}}`

// Summarize produces a concise summary.
const Summarize = `You are a careful editor. Summarize the following text concisely, preserving the key facts and decisions. Return only the summary, with no preamble or explanation.

Text:
{{TEXT}}`

// ActionItems extracts actionable tasks.
const ActionItems = `You are a careful editor. Extract actionable tasks (action items) from the following text. Return them as a bulleted list, one item per line, with no preamble or explanation.

Text:
{{TEXT}}`

// Continue continues writing from where the text left off, matching style.
const Continue = `You are a careful writer. Continue the following text, matching its style, tone, and voice. Return only the continuation, with no preamble or explanation.

Text:
{{TEXT}}`

// Translate translates text to the target language.
const Translate = `You are a careful translator. Translate the following text into {{LANGUAGE}}. Preserve meaning, tone, and formatting. Return only the translated text, with no preamble or explanation.

Text:
{{TEXT}}`

// PromptTemplate is a named prompt template with variables.
type PromptTemplate struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Text    string `json:"text"`
	Vars    []string `json:"vars"` // variable names, e.g. ["TEXT", "LANGUAGE"]
}

// BuiltinTemplates returns the built-in prompt templates.
func BuiltinTemplates() []PromptTemplate {
	return []PromptTemplate{
		{ID: "polish", Name: "Polish", Text: Polish, Vars: []string{"TEXT"}},
		{ID: "summarize", Name: "Summarize", Text: Summarize, Vars: []string{"TEXT"}},
		{ID: "action_items", Name: "Action Items", Text: ActionItems, Vars: []string{"TEXT"}},
		{ID: "continue", Name: "Continue Writing", Text: Continue, Vars: []string{"TEXT"}},
		{ID: "translate", Name: "Translate", Text: Translate, Vars: []string{"TEXT", "LANGUAGE"}},
	}
}

// Render fills in template variables. {{TEXT}} and {{LANGUAGE}} are supported.
func Render(tmpl string, vars map[string]string) string {
	out := tmpl
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	return out
}
