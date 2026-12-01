package middleware

import (
	"bytes"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/render"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/flags"
)

type RouteErrorCode string

const (
	RouteErrorInvalidRequest RouteErrorCode = "invalid_request"
	RouteErrorNoDecision     RouteErrorCode = "no_decision"
)

func AbortRouteError(c *gin.Context, status int, code RouteErrorCode, message string) {
	c.AbortWithStatusJSON(status, compactRouteError(string(code), message, ""))
}

func WithRouteErrorEnvelope() gin.HandlerFunc {
	return func(c *gin.Context) {
		writer := &routeErrorEnvelopeWriter{ResponseWriter: c.Writer, c: c}
		c.Writer = writer
		defer func() {
			writer.flush()
			c.Writer = writer.ResponseWriter
		}()
		c.Next()
	}
}

type routeErrorEnvelopeWriter struct {
	gin.ResponseWriter
	c         *gin.Context
	buffering bool
	status    int
	body      bytes.Buffer
}

func (w *routeErrorEnvelopeWriter) WriteHeader(status int) {
	if !w.buffering && !w.ResponseWriter.Written() && status >= http.StatusBadRequest &&
		flags.RouteDecisionFormatFrom(w.c.Request.Context()) == flags.RouteDecisionFormatCompact {
		w.buffering = true
	}
	if w.buffering {
		w.status = status
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *routeErrorEnvelopeWriter) WriteHeaderNow() {
	if !w.buffering {
		w.ResponseWriter.WriteHeaderNow()
	}
}

func (w *routeErrorEnvelopeWriter) Write(data []byte) (int, error) {
	if w.buffering {
		return w.body.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

func (w *routeErrorEnvelopeWriter) WriteString(s string) (int, error) {
	if w.buffering {
		return w.body.WriteString(s)
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *routeErrorEnvelopeWriter) Status() int {
	if w.buffering {
		return w.status
	}
	return w.ResponseWriter.Status()
}

func (w *routeErrorEnvelopeWriter) Written() bool {
	return w.buffering || w.ResponseWriter.Written()
}

func (w *routeErrorEnvelopeWriter) flush() {
	if !w.buffering {
		return
	}
	w.buffering = false
	errorBody := compactRouteErrorBody(w.status, w.body.Bytes())
	w.ResponseWriter.Header().Del("Content-Length")
	w.ResponseWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.ResponseWriter.WriteHeader(w.status)
	_ = render.JSON{Data: errorBody}.Render(w.ResponseWriter)
}

func compactRouteErrorBody(status int, raw []byte) gin.H {
	parsed := gjson.ParseBytes(raw)
	errField := parsed.Get("error")
	var code, message, betaURL string
	switch {
	case errField.Type == gjson.String:
		code = errField.String()
		message = parsed.Get("message").String()
	case errField.IsObject():
		code = errField.Get("code").String()
		if code == "" {
			code = errField.Get("type").String()
		}
		message = errField.Get("message").String()
		betaURL = errField.Get("beta_url").String()
	}
	if betaURL == "" {
		betaURL = parsed.Get("base_url").String()
	}
	if code == "" && status >= http.StatusInternalServerError {
		code = string(RouteErrorNoDecision)
	} else if code == "" {
		code = string(RouteErrorInvalidRequest)
	}
	if message == "" {
		message = http.StatusText(status)
	}
	return compactRouteError(code, message, betaURL)
}

func compactRouteError(code, message, betaURL string) gin.H {
	errorBody := gin.H{"code": code, "message": message}
	if betaURL != "" {
		errorBody["beta_url"] = betaURL
	}
	return gin.H{"error": errorBody}
}
