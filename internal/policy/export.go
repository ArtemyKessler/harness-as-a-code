package policy

// Heuristics shared with hac import (import design §5.2).

// SecretLiteral reports whether a value looks like a credential (a known token format).
func SecretLiteral(v string) bool { return containsSecret([]byte(v)) }

// SecretEnvName reports whether an environment variable name looks like it holds a secret.
func SecretEnvName(name string) bool { return secretEnv.MatchString(name) }

// CredentialHeader reports whether an HTTP header carries credentials and must come from a secret.
func CredentialHeader(name string) bool { return credHeader.MatchString(name) }

// WildcardExec reports whether a permission allows arbitrary execution (rule policy.wildcard-exec).
func WildcardExec(allow string) bool { return wildcardExec.MatchString(allow) }

// SecretFileName reports whether a path looks like a secret file (rule policy.seed-secret).
func SecretFileName(p string) bool { return secretName(p) }
