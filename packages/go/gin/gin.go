// Package botguardgin adapts the BotGuard Go SDK to gin.
//
//	client, _ := botguard.New(endpoint, secretID, secretKey, botguard.WithAppKey("app_xxx"))
//	r.POST("/login", botguardgin.Protect(botguard.NewGuard(client, "login")), loginHandler)
//
//	func loginHandler(c *gin.Context) {
//		res, _ := botguardgin.Result(c) // risk level, challenge kind ...
//	}
package botguardgin

import (
	"strconv"
	"time"

	botguard "github.com/dkeepersun/BotGuard/packages/go"
	"github.com/gin-gonic/gin"
)

// ContextKey is where Protect stores the passed *botguard.Result in the gin
// context; the request context carries it too (botguard.ResultFrom).
const ContextKey = "botguard.result"

// Option configures Protect.
type Option func(*options)

type options struct {
	onReject   func(*gin.Context, *botguard.Result)
	onError    func(*gin.Context, error)
	intentFrom func(*gin.Context) string
	clientIP   bool
}

// OnReject replaces the response for a rejected token (default: 403
// {"code":"BOTGUARD_REJECTED","reason":...,"message":...}). Protect aborts
// the chain after it returns, so the protected handler never runs, even when
// the callback only writes a response; one that writes nothing gets the
// default status.
func OnReject(f func(*gin.Context, *botguard.Result)) Option {
	return func(o *options) { o.onReject = f }
}

// OnError replaces the response for a *botguard.CallerError or
// *botguard.UnknownError (default: log it, then 500 BOTGUARD_MISCONFIGURED
// or 503 BOTGUARD_UNAVAILABLE). As with OnReject, Protect aborts the chain
// after it returns.
func OnError(f func(*gin.Context, error)) Option {
	return func(o *options) { o.onError = f }
}

// ClientIP forwards Gin's c.ClientIP() (resolved against
// Engine.SetTrustedProxies) to the guard as VerifyRequest.ClientIP. An empty
// or unparseable value is omitted safely.
func ClientIP() Option {
	return func(o *options) { o.clientIP = true }
}

// WithIntentExtractor extracts the raw UTF-8 business subject (1–512 bytes,
// e.g. "user:"+c.PostForm("username")) from the Gin context for
// VerifyRequest.Intent. When omitted or returning "", any
// botguard.WithIntentExtractor configured on the Guard is still consulted.
func WithIntentExtractor(f func(*gin.Context) string) Option {
	return func(o *options) { o.intentFrom = f }
}

// Protect lets the request through only when its token passes, reading the
// token, request_id and app key the way the guard was configured.
func Protect(g *botguard.Guard, opts ...Option) gin.HandlerFunc {
	o := options{
		onReject: func(c *gin.Context, res *botguard.Result) {
			status, body := botguard.RejectResponse(res)
			c.AbortWithStatusJSON(status, body)
		},
		onError: func(c *gin.Context, err error) {
			g.Log(c.Request, err)
			status, body, after := botguard.ErrorResponse(err)
			if after > 0 {
				c.Header("Retry-After", strconv.Itoa(int(after/time.Second)))
			}
			c.AbortWithStatusJSON(status, body)
		},
	}
	for _, f := range opts {
		f(&o)
	}
	return func(c *gin.Context) {
		ip := ""
		if o.clientIP {
			ip = c.ClientIP()
		}
		intent := ""
		if o.intentFrom != nil {
			intent = o.intentFrom(c)
		}
		res, err := g.CheckWith(c.Request, ip, intent)
		switch {
		case err != nil:
			o.onError(c, err)
			status, _, _ := botguard.ErrorResponse(err)
			stop(c, status)
		case !res.Passed:
			o.onReject(c, res)
			status, _ := botguard.RejectResponse(res)
			stop(c, status)
		default:
			c.Set(ContextKey, res)
			c.Request = c.Request.WithContext(botguard.WithResult(c.Request.Context(), res))
			c.Next()
		}
	}
}

// stop ends the chain after a rejection or failure. gin runs the next
// handler unless the context is aborted, and gin code commonly answers with
// c.JSON, which does not abort: leaving that to the callback would let a
// rejected request reach the protected handler.
func stop(c *gin.Context, status int) {
	if c.Writer.Written() {
		c.Abort()
		return
	}
	c.AbortWithStatus(status)
}

// Result returns the passed result Protect stored.
func Result(c *gin.Context) (*botguard.Result, bool) {
	v, ok := c.Get(ContextKey)
	if !ok {
		return nil, false
	}
	res, ok := v.(*botguard.Result)
	return res, ok
}
