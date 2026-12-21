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
	State string `json:"state"`
}
