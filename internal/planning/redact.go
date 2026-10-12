package planning

import "regexp"

// secretPatterns match credentials that tools may print into a transcript:
// well-known token formats and the value of an explicit secret assignment.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bsk-(?:ant-)?[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{30,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

// secretAssignment keeps the name and hides the value of NAME=value or
// "name": "value" where the name says it is a secret.
var secretAssignment = regexp.MustCompile(`(?i)([A-Za-z0-9_]*(?:api[_-]?key|secret|token|password|passwd)\\?"?\s*[:=]\s*\\?"?)([^\s"'\\]{8,})`)

const redacted = "[REDACTED]"

// redactSecrets masks credentials in a transcript line before it is stored.
func redactSecrets(line string) string {
	for _, re := range secretPatterns {
		line = re.ReplaceAllString(line, redacted)
	}
	return secretAssignment.ReplaceAllString(line, "${1}"+redacted)
}
