package incontainer

// ForwardsEnv lists the agent's and exec's local port forwards to sandbox services:
// "<local>=<service>:<port>,..." (dev services design §4.1).
const ForwardsEnv = "HAC_FORWARDS"
