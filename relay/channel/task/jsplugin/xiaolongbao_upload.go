package jsplugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const xiaolongbaoUploadWindow = `
local cooldown = redis.call('PTTL', KEYS[2])
local pause = tonumber(ARGV[1])
if pause > 0 then
  if pause > cooldown then redis.call('PSETEX', KEYS[2], pause, '1') end
  return 0
end
if cooldown > 0 then return cooldown end
local clock = redis.call('TIME')
local now = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
local window = tonumber(ARGV[2])
local first = redis.call('LINDEX', KEYS[1], 0)
while first and tonumber(first) <= now - window do
  redis.call('LPOP', KEYS[1])
  first = redis.call('LINDEX', KEYS[1], 0)
end
if redis.call('LLEN', KEYS[1]) >= tonumber(ARGV[3]) then
  return tonumber(first) + window - now
end
redis.call('RPUSH', KEYS[1], now)
redis.call('PEXPIRE', KEYS[1], window)
return 0
`

const uploadsPerMinute = 30

type uploadWindow struct {
	starts      []time.Time
	pausedUntil time.Time
}

type uploadLimiter struct {
	mu        sync.Mutex
	windows   map[string]*uploadWindow
	nextSweep time.Time
}

var xiaolongbaoUploads = &uploadLimiter{}

var validUploadRequestID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`).MatchString

func newAssetUploadAttempt(stage submitStage, attempt int) submitStage {
	exchange := submitStage{logCtx: stage.logCtx, started: time.Now(), fields: fmt.Sprintf("%s upload_attempt=%d", stage.fields, attempt)}
	exchange.log("start", "")
	return exchange
}

func (limiter *uploadLimiter) update(ctx context.Context, key string, pause time.Duration) (time.Duration, error) {
	if common.RedisEnabled && common.RDB != nil {
		millis, err := common.RDB.Eval(ctx, xiaolongbaoUploadWindow, []string{key, key + ":pause"}, pause.Milliseconds(), time.Minute.Milliseconds(), uploadsPerMinute).Int64()
		return time.Duration(millis) * time.Millisecond, err
	}
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	if limiter.windows == nil {
		limiter.windows = make(map[string]*uploadWindow)
	}
	if !now.Before(limiter.nextSweep) {
		for account, window := range limiter.windows {
			if !window.pausedUntil.After(now) && (len(window.starts) == 0 || !window.starts[len(window.starts)-1].After(cutoff)) {
				delete(limiter.windows, account)
			}
		}
		limiter.nextSweep = now.Add(time.Minute)
	}
	window := limiter.windows[key]
	if window == nil {
		window = &uploadWindow{}
		limiter.windows[key] = window
	}
	if pause > 0 {
		if until := now.Add(pause); until.After(window.pausedUntil) {
			window.pausedUntil = until
		}
		return 0, nil
	}
	if window.pausedUntil.After(now) {
		return window.pausedUntil.Sub(now), nil
	}
	for len(window.starts) > 0 && !window.starts[0].After(cutoff) {
		window.starts = window.starts[1:]
	}
	if len(window.starts) >= uploadsPerMinute {
		return window.starts[0].Sub(cutoff), nil
	}
	window.starts = append(window.starts, now)
	return 0, nil
}

func (limiter *uploadLimiter) wait(ctx context.Context, key string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		delay, err := limiter.update(ctx, key, 0)
		if err != nil || delay == 0 {
			return err
		}
		if delay > time.Minute {
			return errors.New("upload account paused")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func xiaolongbaoUploadKey(pluginKey, apiKey string) string {
	if pluginKey != "xiaolongbao" && pluginKey != "waibibabu" {
		return ""
	}
	return "task:asset-upload:xlb:{" + bodySHA256([]byte(apiKey)) + "}"
}

func uploadRetryDelay(status int, err error, retryAfter string, attempt int) time.Duration {
	switch status {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	case 0, http.StatusCreated:
		var networkError net.Error
		if !(errors.As(err, &networkError) && networkError.Timeout()) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) &&
			!errors.Is(err, syscall.ECONNRESET) && !errors.Is(err, syscall.ECONNABORTED) && !errors.Is(err, syscall.EPIPE) {
			return 0
		}
	default:
		return 0
	}
	delay := time.Second << attempt
	retryAfter = strings.TrimSpace(retryAfter)
	if seconds, err := strconv.ParseUint(retryAfter, 10, 32); err == nil {
		delay = max(delay, time.Duration(min(seconds, 86400))*time.Second)
	} else if until, err := http.ParseTime(retryAfter); err == nil {
		delay = max(delay, min(time.Until(until), 24*time.Hour))
	}
	return delay
}
