# Story elaboration, next turn

You are continuing the conversation of this session. Only what changed since your last answer follows. Answer the new message(s) following your instructions and the output schema. The story stays a complete one (context, goal, decisions, scope, out of scope, acceptance criteria), neither split into tasks nor planned.
{{if .StoryChanged}}
## The story changed

The story is now at v{{.StoryVersion}}. Its full text:

{{.Story}}
{{end}}{{if .DraftChanged}}
## The draft changed

{{if .Draft}}This is the current draft ({{.DraftSource}}), the one to work from. When you propose a new one, send the whole text.

{{.Draft}}
{{else}}There is no draft now.
{{end}}{{end}}
## New messages
{{range .New}}
### {{.Role}}

{{.Content}}
{{end}}
