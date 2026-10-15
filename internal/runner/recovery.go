package runner

import "strings"

func missingAgentSession(message string) bool {
	s := strings.ToLower(message)
	return strings.Contains(s, "no conversation found with session id") || strings.Contains(s, "session not found")
}
func temporaryUsageLimit(message string) bool {
	s := strings.ToLower(message)
	return strings.Contains(s, "you've hit your session limit") || strings.Contains(s, "usage limit") || strings.Contains(s, "rate limit") || strings.Contains(s, "rate_limit_error")
}
