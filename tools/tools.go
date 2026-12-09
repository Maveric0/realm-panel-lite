// Package tools holds the shell scripts of this repository. The panel hands
// out install-agent.sh at /dl/install-agent.sh.
package tools

import _ "embed"

// InstallAgent is install-agent.sh, which installs the agent and gost on a
// forwarding server.
//
//go:embed install-agent.sh
var InstallAgent []byte
