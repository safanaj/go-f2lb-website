package ccli

import (
	"os"

	flag "github.com/spf13/pflag"
)

var socketPath, fallbackSocketPath string

// AddFlags registers the cardano-node socket flags. The sockets are used
// for the node-to-client queries of this package (node tip, protocol
// parameters, epoch nonces): the primary one, the fallback one and the
// CARDANO_NODE_SOCKET_PATH environment variable are tried in order.
func AddFlags(fs *flag.FlagSet) {
	fs.StringVar(&socketPath, "cardano-node-socket-path", "", "")
	fs.StringVar(&fallbackSocketPath, "fallback-cardano-node-socket-path", "", "")
}

func availableAsSocket(fn string) bool {
	fi, err := os.Stat(fn)
	if err != nil {
		return false
	}
	return fi.Mode().Type()&os.ModeSocket == os.ModeSocket
}
