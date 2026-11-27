package arch

import "agentws/internal/provisioning/system"

func cmd(prog string, args ...string) system.Command { return system.Command{Path: prog, Args: args} }
