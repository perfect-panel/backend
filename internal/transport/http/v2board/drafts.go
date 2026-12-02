package v2board

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/perfect-panel/backend/pkg/logger"
	"github.com/redis/go-redis/v9"
)

// An issued draft is redeemable for two hours. Its single, expiring Redis
// key counts in-flight creates. The permanent order and its idempotency key
// live in SQL. Missing draft state never authorizes a new purchase.
type draftStore struct{ db *redis.Client }

func draftKey(key string) string { return "v2board:draft:" + key }

func (d draftStore) issue(ctx context.Context, key string) error {
	created, err := d.db.SetNX(ctx, draftKey(key), 0, time.Duration(draftLife)*time.Second).Result()
	if err != nil {
		return err
	}
	if !created {
		return errors.New("legacy draft already exists")
	}
	return nil
}
func (d draftStore) exists(ctx context.Context, key string) (bool, error) {
	count, err := d.db.Exists(ctx, draftKey(key)).Result()
	return count != 0, err
}

var beginDraft = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
return redis.call('INCR', KEYS[1])`)
var finishDraft = redis.NewScript(`
if tonumber(redis.call('GET', KEYS[1]) or '0') > 0 then
  return redis.call('DECR', KEYS[1])
end
return 0`)
var cancelDraft = redis.NewScript(`
if tonumber(redis.call('GET', KEYS[1]) or '0') > 0 then return 0 end
redis.call('DEL', KEYS[1])
return 1`)

func (d draftStore) begin(ctx context.Context, key string) error {
	n, err := beginDraft.Run(ctx, d.db, []string{draftKey(key)}).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return abort(http.StatusConflict, "订单已取消或过期")
	}
	return nil
}
func (d draftStore) finish(ctx context.Context, key string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := finishDraft.Run(cleanup, d.db, []string{draftKey(key)}).Err(); err != nil {
		logger.WithContext(ctx).Error("legacy draft checkout cleanup failed")
	}
}
func (d draftStore) cancel(ctx context.Context, key string) error {
	n, err := cancelDraft.Run(ctx, d.db, []string{draftKey(key)}).Int()
	if err != nil {
		return err
	}
	if n == 0 {
		return abort(http.StatusConflict, "订单正在结账，请稍后重试")
	}
	return nil
}
