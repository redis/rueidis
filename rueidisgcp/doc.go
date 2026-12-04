// Package rueidisgcp connects rueidis to Google Cloud Memorystore for Valkey with native
// Google Cloud authentication.
//
// NewClient takes the same rueidis.ClientOption as rueidis.NewClient, plus Options, and
// returns a ready rueidis.Client:
//
//	client, err := rueidisgcp.NewClient(ctx, rueidis.ClientOption{
//		InitAddress: []string{"10.0.0.15:6379"}, // the instance's discovery endpoint
//	}, rueidisgcp.WithDefaultIAM())
//
// NewClient fills Memorystore defaults (retry backoff, cluster topology refresh through the
// discovery endpoint, reads sent to the reader endpoint) into the fields left empty, and
// adds the credentials its Options ask for:
//   - WithDefaultIAM authenticates with IAM access tokens from Application Default
//     Credentials, which are replaced on live connections before they expire.
//   - WithIAMOptions does the same with your own token source, username or refresh settings.
//   - WithTokenAuth authenticates with Token Auth, using a token from Secret Manager, a fixed
//     value or your own source. Secret Manager and your own source are re-read regularly, so
//     a rotated token reaches live connections.
//
// Two more Options are about replica reads:
//   - WithZoneAwareReads sends the reads of a cluster to replicas in the caller's zone
//     first, using DetectCurrentGCPZone.
//   - WithReadYourWrites keeps the reads of a hash slot on the primary for a while after the
//     client writes to it.
//
// NewClient also retries Memorystore's IAM backend errors (ERR_IAM_EXHAUSTED, ERR_IAM_OTHER)
// while it connects, and after such an error makes new connections wait before dialing.
//
// Memorystore blocks the commands that change the server configuration, persistence or
// lifecycle, such as CONFIG SET, BGSAVE and SHUTDOWN, and answers them with NOPERM;
// rueidis.IsRedisNoPerm recognizes that reply.
//
// ResolveClientOption returns the same rueidis.ClientOption without connecting, for
// rueidis.NewClient or other rueidis modules such as rueidisotel.
package rueidisgcp
