// Lifecycle observer for embedders (the mobile bridge). It only reports what
// Run is doing and does not change protocol or retry behaviour.

package client

// States reported through the hook installed with SetStateHook.
const (
	StateScanning     = "scanning"
	StateInitializing = "initializing"
	StateConnected    = "connected"
)

// SetStateHook installs fn to observe Run's lifecycle. A non-nil err means the
// phase failed and Run will retry. Call it before Run. fn runs on Run's
// goroutine, so it must not block.
func (c *Client) SetStateHook(fn func(state string, err error)) {
	c.stateHook = fn
}

func (c *Client) emitState(state string, err error) {
	if c.stateHook != nil {
		c.stateHook(state, err)
	}
}
