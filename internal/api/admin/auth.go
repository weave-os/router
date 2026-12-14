package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

func remotePeerIP(c *gin.Context) string {
	addr := c.Request.RemoteAddr
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

const maxAdminLoginBodyBytes = 4 << 10

type loginRequest struct {
	Password string `json:"password"`
}

type loginResponse struct {
	OK        bool      `json:"ok"`
	ExpiresAt time.Time `json:"expires_at"`
}

type meResponse struct {
	Authenticated bool   `json:"authenticated"`
	Subject       string `json:"subject,omitempty"`
}

func LoginHandler(authSvc *auth.Service, cfg Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !authSvc.AdminLoginEnabled() {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"error": "admin_login_disabled",
				"hint":  "Set ROUTER_ADMIN_PASSWORD on the router to enable dashboard login.",
			})
			return
		}
		if c.Request.Body == nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "missing_password"})
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxAdminLoginBodyBytes))
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request_too_large"})
				return
			}
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "missing_password"})
			return
		}
		var req loginRequest
		dec := json.NewDecoder(bytes.NewReader(body))
		if err := dec.Decode(&req); err != nil || dec.Decode(new(any)) != io.EOF || req.Password == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "missing_password"})
			return
		}
		peerIP := remotePeerIP(c)
		if err := authSvc.VerifyAdminPasswordFromIP(peerIP, req.Password); err != nil {
			if errors.Is(err, auth.ErrAdminLoginRateLimited) {
				observability.FromGin(c).Info("Admin login rejected: rate limited", "remote_ip", peerIP)
				c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
					"error": "too_many_attempts",
					"hint":  "Wait a few minutes before trying again.",
				})
				return
			}
			observability.FromGin(c).Info("Admin login rejected: wrong password", "remote_ip", peerIP)
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid_credentials"})
			return
		}
		token, expiresAt, err := authSvc.IssueAdminSession()
		if err != nil {
			observability.FromGin(c).Error("Failed to issue admin session", "err", err)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "session_issue_failed"})
			return
		}
		setAdminSessionCookie(c, token, expiresAt, cfg.secureCookie())
		observability.FromGin(c).Info("Admin login succeeded")
		c.JSON(http.StatusOK, loginResponse{OK: true, ExpiresAt: expiresAt})
	}
}

func LogoutHandler(cfg Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		clearAdminSessionCookie(c, cfg.secureCookie())
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

func MeHandler(authSvc *auth.Service, cfg Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !authSvc.AdminLoginEnabled() {
			c.JSON(http.StatusOK, meResponse{Authenticated: false})
			return
		}
		cookie, err := c.Cookie(auth.AdminSessionCookieName)
		if err != nil || cookie == "" {
			c.JSON(http.StatusOK, meResponse{Authenticated: false})
			return
		}
		principal, err := authSvc.VerifyAdminSession(cookie)
		if err != nil {
			if !errors.Is(err, auth.ErrAdminSessionInvalid) {
				observability.FromGin(c).Error("Admin session verify errored", "err", err)
			}
			clearAdminSessionCookie(c, cfg.secureCookie())
			c.JSON(http.StatusOK, meResponse{Authenticated: false})
			return
		}
		c.JSON(http.StatusOK, meResponse{Authenticated: true, Subject: principal.Subject})
	}
}

func setAdminSessionCookie(c *gin.Context, token string, expiresAt time.Time, cookieSecure bool) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(auth.AdminSessionCookieName, token, maxAge, "/", "", cookieSecure, true)
}

func clearAdminSessionCookie(c *gin.Context, cookieSecure bool) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(auth.AdminSessionCookieName, "", -1, "/", "", cookieSecure, true)
}
