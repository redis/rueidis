package om

import (
	"context"
	"reflect"
	"testing"

	"github.com/redis/rueidis"
)

type cursorRecordingClient struct {
	rueidis.Client
	commands [][]string
}

func (c *cursorRecordingClient) B() rueidis.Builder { return rueidis.Builder{} }

func (c *cursorRecordingClient) Do(ctx context.Context, cmd rueidis.Completed) rueidis.RedisResult {
	c.commands = append(c.commands, append([]string(nil), cmd.Commands()...))
	return rueidis.NewResult(rueidis.RedisMessage{}, ctx.Err())
}

func TestAggregateCursorPreCanceledReadCanBeDeleted(t *testing.T) {
	client := &cursorRecordingClient{}
	first := []map[string]string{{"key": "value"}}
	cursor := newAggregateCursor("idx", client, first, 123, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if got, err := cursor.Read(ctx); err != nil || !reflect.DeepEqual(got, first) {
		t.Fatalf("buffered read = %v, %v; want %v, nil", got, err, first)
	}
	if got, err := cursor.Read(ctx); got != nil || err != context.Canceled {
		t.Fatalf("canceled read = %v, %v; want nil, context.Canceled", got, err)
	}
	if err := cursor.Del(context.Background()); err != nil {
		t.Fatalf("delete: %v", err)
	}
	want := [][]string{{"FT.CURSOR", "DEL", "idx", "123"}}
	if !reflect.DeepEqual(client.commands, want) {
		t.Fatalf("commands = %v; want %v", client.commands, want)
	}
}
