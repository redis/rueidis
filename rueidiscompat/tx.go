package rueidiscompat

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/redis/rueidis"
)

var TxFailedErr = errors.New("redis: transaction failed")

var _ Pipeliner = (*TxPipeline)(nil)

type rePipeline = Pipeline

func newTxPipeline(real rueidis.Client) *TxPipeline {
	return &TxPipeline{rePipeline: newPipeline(real)}
}

type TxPipeline struct {
	*rePipeline
}

func (c *TxPipeline) Exec(ctx context.Context) ([]Cmder, error) {
	p := c.comp.client.(*proxy)
	if len(p.cmds) == 0 {
		return nil, nil
	}

	rets := c.rets
	cmds := p.cmds
	c.rets = nil
	p.cmds = nil

	cmds = append(cmds, c.comp.client.B().Multi().Build(), c.comp.client.B().Exec().Build())
	for i := len(cmds) - 2; i >= 1; i-- {
		j := i - 1
		cmds[j], cmds[i] = cmds[i], cmds[j]
	}

	resp := p.DoMulti(ctx, cmds...)
	results, err := resp[len(resp)-1].ToArray()
	if rueidis.IsRedisNil(err) {
		err = TxFailedErr
	}
	if err != nil {
		// EXEC failed, so there are no results. Like go-redis, give each command
		// the error it got when it was queued, or else the error of EXEC.
		for i, ret := range rets {
			if qerr := resp[i+1].Error(); qerr != nil {
				ret.SetErr(qerr)
			} else {
				ret.SetErr(err)
			}
		}
		return rets, err
	}
	for i, r := range results {
		rets[i].SetErr(nil)
		rets[i].from(rueidis.NewResult(r, resp[i+1].NonRedisError()))
		if err == nil {
			err = rets[i].Err()
		}
	}
	return rets, err
}

func (c *TxPipeline) Pipelined(ctx context.Context, fn func(Pipeliner) error) ([]Cmder, error) {
	if err := fn(c); err != nil {
		return nil, err
	}
	return c.Exec(ctx)
}

func (c *TxPipeline) Pipeline() Pipeliner {
	return c
}

func (c *TxPipeline) TxPipelined(ctx context.Context, fn func(Pipeliner) error) ([]Cmder, error) {
	return c.Pipelined(ctx, fn)
}

func (c *TxPipeline) TxPipeline() Pipeliner {
	return c
}

var _ rueidis.Client = (*txproxy)(nil)

type txproxy struct {
	rueidis.CoreClient
}

func (p *txproxy) DoCache(_ context.Context, _ rueidis.Cacheable, _ time.Duration) (resp rueidis.RedisResult) {
	panic("not implemented")
}

func (p *txproxy) DoMultiCache(_ context.Context, _ ...rueidis.CacheableTTL) (resp []rueidis.RedisResult) {
	panic("not implemented")
}

func (p *txproxy) DoStream(_ context.Context, _ rueidis.Completed) rueidis.RedisResultStream {
	panic("not implemented")
}

func (p *txproxy) DoMultiStream(_ context.Context, _ ...rueidis.Completed) rueidis.MultiRedisResultStream {
	panic("not implemented")
}

func (p *txproxy) Dedicated(_ func(rueidis.DedicatedClient) error) (err error) {
	panic("not implemented")
}

func (p *txproxy) Dedicate() (client rueidis.DedicatedClient, cancel func()) {
	panic("not implemented")
}

func (p *txproxy) Nodes() map[string]rueidis.Client {
	panic("not implemented")
}

func (p *txproxy) Mode() rueidis.ClientMode {
	panic("not implemented")
}

type Tx interface {
	CoreCmdable
	Watch(ctx context.Context, keys ...string) *StatusCmd
	Unwatch(ctx context.Context, keys ...string) *StatusCmd
	Close(ctx context.Context) error
}

func newTx(client rueidis.DedicatedClient, cancel func()) *tx {
	return &tx{CoreCmdable: NewAdapter(&txproxy{CoreClient: client}), cancel: cancel}
}

type tx struct {
	CoreCmdable
	cancel func()
	once   sync.Once
}

// unwatchTimeout bounds the UNWATCH sent by tx.Close, so an unresponsive
// server cannot hold the dedicated connection until the connection timeout.
const unwatchTimeout = time.Second

func (t *tx) Watch(ctx context.Context, keys ...string) *StatusCmd {
	ret := &StatusCmd{}
	if len(keys) != 0 {
		client := t.CoreCmdable.(*Compat).client
		ret.from(client.Do(ctx, client.B().Watch().Key(keys...).Build()))
	}
	return ret
}

func (t *tx) Unwatch(ctx context.Context, _ ...string) *StatusCmd {
	ret := &StatusCmd{}
	client := t.CoreCmdable.(*Compat).client
	ret.from(client.Do(ctx, client.B().Unwatch().Build()))
	return ret
}

// Close clears any watched keys and releases the dedicated connection.
// UNWATCH runs even if ctx is already done, but with its own short deadline.
// If it fails, the keys may still be watched, so the connection is closed
// instead of going back to the pool. Like go-redis, Close returns nil.
func (t *tx) Close(ctx context.Context) error {
	t.once.Do(func() {
		client := t.CoreCmdable.(*Compat).client
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unwatchTimeout)
		err := client.Do(uctx, client.B().Unwatch().Build()).Error()
		cancel()
		if err != nil {
			client.Close()
		}
		t.cancel()
	})
	return nil
}

func (c *TxPipeline) GetToBuffer(ctx context.Context, key string, buf []byte) *ZeroCopyStringCmd {
	panic("GetToBuffer is not supported in TxPipeline")
}

func (c *TxPipeline) SetFromBuffer(ctx context.Context, key string, buf []byte) *StatusCmd {
	return c.rePipeline.SetFromBuffer(ctx, key, buf)
}
