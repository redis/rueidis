package rueidisgcp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/redis/rueidis"
)

// selectDBRefusals are the replies of an instance that has no database ClientOption.SelectDB,
// which rueidis selects with SELECT on every new connection. rueidis drops their "ERR ".
var selectDBRefusals = []string{
	"SELECT is not allowed in cluster mode", // Cluster Mode Enabled, before Valkey 9.0
	"DB index is out of range",              // no such database
}

// explainSelectDB adds a hint when the instance has no database selectDB, the
// ClientOption.SelectDB. Its number of databases is set when it is created, and rueidisgcp
// can't tell it before connecting, so only the instance's reply shows it. Other errors, and a
// SELECT refusal when selectDB is 0, are returned as they are.
func explainSelectDB(err error, selectDB int) error {
	if selectDB != 0 && isSelectDBRefusal(err) {
		return fmt.Errorf("rueidisgcp: the instance has no database %d (ClientOption.SelectDB); an instance's number of "+
			"databases is set when it is created: databases for Cluster Mode Disabled (16 by default), "+
			"cluster-databases for Cluster Mode Enabled (Valkey 9.0 and later, 1 by default): %w", selectDB, err)
	}
	return err
}

// isSelectDBRefusal reports whether err is an instance's reply to a SELECT of a database it
// doesn't have.
func isSelectDBRefusal(err error) bool {
	var verr *rueidis.RedisError
	if !errors.As(err, &verr) {
		return false
	}
	for _, refusal := range selectDBRefusals {
		if strings.Contains(verr.Error(), refusal) {
			return true
		}
	}
	return false
}
