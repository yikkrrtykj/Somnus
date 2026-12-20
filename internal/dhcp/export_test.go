package dhcp

// Validate checks a configuration (without secrets) the way pre-flight
// reports it: a stable code per problem.
func Validate(kind, address string, port int, rawURL, username string, refresh int) []string {
	return ValidateConfig(Config{
		Kind:           kind,
		Address:        address,
		Port:           port,
		URL:            rawURL,
		Credentials:    Credentials{Username: username},
		RefreshSeconds: refresh,
	})
}

// ParseCiscoExcluded expands "ip dhcp excluded-address" lines, refusing
// ranges wider than 65536 addresses (V1).
func ParseCiscoExcluded(text string) []string {
	out, _ := parseCiscoExcluded(text)
	return out
}
