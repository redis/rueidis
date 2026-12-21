package rueidisgcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/redis/rueidis"
)

// Option configures what NewClient and ResolveClientOption add to a rueidis.ClientOption:
// IAM credentials (WithIAMOptions, WithDefaultIAM) or Token Auth credentials
// (WithTokenAuth), and zone-aware replica reads (WithZoneAwareReads). WithReadYourWrites
// configures the client NewClient returns. Settings rueidis already has a field for, such
// as addresses and timeouts, are set on the rueidis.ClientOption itself. Later options
// override earlier ones of the same kind; IAM and Token Auth options can't be combined.
type Option func(*config)

// config collects the Options of one NewClient or ResolveClientOption call.
type config struct {
	iam                  *IAMAuthOptions   // IAM settings (WithIAMOptions, WithDefaultIAM); nil when not given
	token                *TokenAuthOptions // Token Auth settings (WithTokenAuth); nil when not given
	zoneAwareReads       bool              // WithZoneAwareReads
	readYourWritesWindow time.Duration     // WithReadYourWrites; 0 when not given
}

// newConfig applies opts in order, skipping nil ones.
func newConfig(opts []Option) config {
	var c config
	for _, o := range opts {
		if o != nil {
			o(&c)
		}
	}
	return c
}

// Defaults NewClient fills into the rueidis.ClientOption fields left at zero. Timeouts are
// not among them: Dialer.Timeout, Dialer.KeepAlive and ConnWriteTimeout keep rueidis's
// defaults.
const (
	// defaultShardsRefreshInterval is how often a cluster client re-reads the cluster
	// topology. rueidis starts each refresh after a short random delay, so many clients
	// don't query the cluster at the same moment.
	defaultShardsRefreshInterval = 10 * time.Second
	// setupTimeout caps one-off setup calls (credential discovery, the first Token Auth
	// read) and connecting, when the caller's context has no earlier deadline.
	setupTimeout = 15 * time.Second
)

var errNoEndpoint = errors.New("rueidisgcp: no endpoint: set ClientOption.InitAddress")

// NewClient returns a rueidis.Client for Memorystore for Valkey. It takes the same
// rueidis.ClientOption as rueidis.NewClient: InitAddress holds the discovery endpoint (cluster
// mode) or the primary endpoint (cluster mode disabled), and Standalone.ReplicaAddress the
// reader endpoint, if any. NewClient fills the Memorystore defaults into the fields left at
// their zero value, adds the credentials opts ask for, and connects.
//
// ctx bounds credential setup; a ctx that has ended by then stops NewClient before it
// connects. rueidis connects and authenticates while it builds the client, so setup needs
// working credentials. Token refreshes never use ctx.
//
// Memorystore IAM backend errors (ERR_IAM_EXHAUSTED, ERR_IAM_OTHER) during the handshake are
// retried with backoff until ctx ends, or for at most 15s when ctx has no earlier deadline;
// ctx is checked between connection attempts, not during one. Memorystore also answers an
// invalid username with ERR_IAM_OTHER, so that error is retried only a few times for a
// username other than "default" (or none). When an ACL rule refuses CLIENT TRACKING, the
// error says so.
//
// If the reader endpoint refuses connections because the instance has no replicas, NewClient
// connects to the primary endpoint, and switches to the reader endpoint once it accepts
// connections. With WithReadYourWrites, reads of a hash slot the client has just written to go
// to the primary.
//
// rueidis selects ClientOption.SelectDB on every new connection. When the instance has no
// such database, the error says how an instance gets its databases, and wraps the instance's
// reply: use errors.As, not rueidis.IsRedisErr, to get the *rueidis.RedisError.
func NewClient(ctx context.Context, option rueidis.ClientOption, opts ...Option) (rueidis.Client, error) {
	opt, err := ResolveClientOption(ctx, option, opts...)
	if err != nil {
		return nil, err
	}
	client, err := connectWithRetries(ctx, opt, newConfig(opts).readYourWritesWindow)
	if err != nil {
		return nil, explainSelectDB(err, opt.SelectDB)
	}
	return client, nil
}

// ResolveClientOption returns the rueidis.ClientOption NewClient would connect with, without
// connecting, for callers who build the client themselves (rueidis.NewClient,
// rueidisotel.NewClient) or want to inspect it.
//
// The option keeps the credentials, the defaults and the dial gate of WithIAMOptions.
// Building the client that way skips NewClient's connect-time handling: the retries of
// Memorystore IAM backend errors during the handshake, the CLIENT TRACKING hint, and the
// SelectDB hint.
func ResolveClientOption(ctx context.Context, option rueidis.ClientOption, opts ...Option) (rueidis.ClientOption, error) {
	cfg := newConfig(opts)
	if len(option.InitAddress) == 0 {
		return rueidis.ClientOption{}, errNoEndpoint
	}
	if cfg.iam != nil && cfg.token != nil {
		return rueidis.ClientOption{}, errors.New("rueidisgcp: WithTokenAuth can't be combined with WithIAMOptions or WithDefaultIAM: an instance uses either IAM or Token Auth")
	}
	if field := callerAuthField(option); field != "" && cfg.iam != nil {
		return rueidis.ClientOption{}, fmt.Errorf("rueidisgcp: ClientOption.%s conflicts with WithIAMOptions, which supplies the AUTH token", field)
	}
	if field := callerAuthField(option); field != "" && cfg.token != nil {
		return rueidis.ClientOption{}, fmt.Errorf("rueidisgcp: ClientOption.%s conflicts with WithTokenAuth, which supplies the AUTH token", field)
	}
	if cfg.zoneAwareReads && option.ReplicaOnly && len(option.Standalone.ReplicaAddress) == 0 {
		return rueidis.ClientOption{}, errZoneAwareReadsReplicaOnly
	}
	opt := withDefaults(option)
	if cfg.iam != nil {
		iam, err := withCallerUsername(*cfg.iam, option.Username)
		if err != nil {
			return rueidis.ClientOption{}, err
		}
		p, err := NewIAMTokenProvider(ctx, iam)
		if err != nil {
			return rueidis.ClientOption{}, err
		}
		opt.AuthCredentialsFn = p.AuthCredentialsFn()
		installDialGate(&opt) // after an ERR_IAM_* rejection, new dials wait with backoff
	}
	if cfg.token != nil {
		tok := *cfg.token // a copy, so the caller's Option is not changed
		username, err := callerUsername(option.Username, tok.Username, "TokenAuthOptions.Username")
		if err != nil {
			return rueidis.ClientOption{}, err
		}
		tok.Username = username
		p, err := newTokenAuthProvider(ctx, tok)
		if err != nil {
			return rueidis.ClientOption{}, err
		}
		opt.AuthCredentialsFn = p.AuthCredentialsFn()
	}
	if cfg.zoneAwareReads {
		var err error
		if opt, err = withZoneAwareReads(ctx, opt); err != nil {
			return rueidis.ClientOption{}, err
		}
	}
	return opt, nil
}

// withDefaults fills the Memorystore defaults into the fields of opt left at their zero
// value.
func withDefaults(opt rueidis.ClientOption) rueidis.ClientOption {
	if len(opt.Standalone.ReplicaAddress) > 0 {
		if opt.SendToReplicas == nil {
			opt.SendToReplicas = sendReadsToReplicas
		}
	} else if co := opt.ClusterOption; co.ShardsRefreshInterval == 0 && !co.PreferInitAddressRefresh && !co.PreferClusterShards {
		// Cluster mode, or not known before connecting. rueidis reads these only in its
		// cluster client, so they are harmless when it falls back to a single-node client.
		// The three are set only if the caller set none of them. A false bool can't be
		// told apart from an unset one, so once the caller sets any of them, all three are
		// left to the caller. Other ClusterOption fields, such as MaxMovedRedirections,
		// are kept and don't affect this. To turn all three off, set them to zero on the
		// ClientOption that ResolveClientOption returns and pass it to rueidis.NewClient.
		opt.ClusterOption.ShardsRefreshInterval = defaultShardsRefreshInterval
		opt.ClusterOption.PreferInitAddressRefresh = true // topology only through InitAddress
		opt.ClusterOption.PreferClusterShards = true
	}
	if opt.RetryDelay == nil {
		opt.RetryDelay = memorystoreRetryDelay // exponential backoff with full jitter
	}
	// Only when the caller set neither: a DialCtxFn takes precedence over a caller's DialFn.
	if opt.DialCtxFn == nil && opt.DialFn == nil {
		// A short wait before redialing an address that just failed. The endpoints are
		// dialed as usual.
		endpoints := slices.Concat(opt.InitAddress, opt.Standalone.ReplicaAddress)
		opt.DialCtxFn = newDialWait(endpoints...).DialCtxFn
	}
	return opt
}

// callerAuthField names the ClientOption credential field the caller set, if any.
// Caller-managed credentials are used as is; an IAM or Token Auth option next to them is an
// error. Username is not one of them: next to one of those options it is the username the
// option sends (see callerUsername).
func callerAuthField(o rueidis.ClientOption) string {
	switch {
	case o.AuthCredentialsFn != nil:
		return "AuthCredentialsFn"
	case o.Password != "":
		return "Password"
	}
	return ""
}

// withCallerUsername returns iam with ClientOption.Username as the IAM username when
// IAMAuthOptions.Username is empty (see callerUsername). iam is a copy, so the caller's
// Option is not changed.
func withCallerUsername(iam IAMAuthOptions, username string) (IAMAuthOptions, error) {
	u, err := callerUsername(username, iam.Username, "IAMAuthOptions.Username")
	if err != nil {
		return IAMAuthOptions{}, err
	}
	iam.Username = u
	return iam, nil
}

// callerUsername returns the username an IAM or Token Auth option sends: own, the option's
// username field (named by ownField), or ClientOption.Username, caller, when own is empty.
// rueidis ignores ClientOption.Username once AuthCredentialsFn is set, so this keeps it
// from being dropped without a word. Two different usernames are an error: only one can be
// sent.
func callerUsername(caller, own, ownField string) (string, error) {
	switch {
	case caller == "" || caller == own:
		return own, nil
	case own == "":
		return caller, nil
	}
	return "", fmt.Errorf("rueidisgcp: ClientOption.Username %q and %s %q differ; set only one of them", caller, ownField, own)
}

// sendReadsToReplicas routes read-only commands to the reader endpoint, except blocking
// ones.
func sendReadsToReplicas(cmd rueidis.Completed) bool {
	// A blocking read, such as XREAD with BLOCK, waits for new data. New data reaches the
	// primary first, so blocking reads stay on the primary.
	return cmd.IsReadOnly() && !cmd.IsBlock()
}
