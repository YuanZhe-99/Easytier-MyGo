package localapi

import "github.com/YuanZhe-99/MyGo-Helper/localipc"

// CurrentSID identifies the account that owns this process's token.
func CurrentSID() string { return localipc.CurrentSID() }
