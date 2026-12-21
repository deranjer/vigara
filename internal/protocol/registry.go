package protocol

const MethodDockerRegistryCredential = "docker.registry.credential"

func init() {
	channelMethodTiers[MethodDockerRegistryCredential] = DockerModeManage
}

// Credentials are write-only. They must not be added to auditing or MCP.
type RegistryCredentialRequest struct {
	Action   string `json:"action"`
	Image    string `json:"image"`
	Username string `json:"username,omitempty"`
	Token    string `json:"token,omitempty"`
}

type RegistryCredentialResult struct {
	State      string                   `json:"state"`
	Registries []RegistryCredentialInfo `json:"registries,omitempty"`
	Allowed    []string                 `json:"allowed,omitempty"`
}

// RegistryCredentialInfo contains only non-secret inventory metadata.
type RegistryCredentialInfo struct {
	Registry   string `json:"registry"`
	Username   string `json:"username"`
	Image      string `json:"image"`
	VerifiedAt string `json:"verifiedAt"`
	Status     string `json:"status"`
}
