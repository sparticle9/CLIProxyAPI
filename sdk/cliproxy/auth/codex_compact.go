package auth

// CodexCompactViaResponses opts a Codex OAuth credential into native in-band
// compaction. API keys and SIWC retain their standalone compact endpoint.
func (a *Auth) CodexCompactViaResponses() bool {
	enabled, _ := a.BoolOption("compact_via_responses")
	return enabled && a.Provider == "codex" && a.AuthKind() == AuthKindOAuth &&
		!IsCodexUseSIWC(a) && !IsPluginVirtualAuth(a) &&
		a.Attributes[AttributeAPIKey] == "" && authMetadataString(a, AttributeAPIKey) == ""
}
