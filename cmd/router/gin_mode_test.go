package main

import (
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestConfigureGinModeDefaultsToRelease(t *testing.T) {
	original := gin.Mode()
	t.Cleanup(func() { gin.SetMode(original) })

	t.Setenv("GIN_MODE", "")
	gin.SetMode(gin.DebugMode)
	configureGinMode()
	assert.Equal(t, gin.ReleaseMode, gin.Mode())
}

func TestConfigureGinModeRespectsExplicitMode(t *testing.T) {
	original := gin.Mode()
	t.Cleanup(func() { gin.SetMode(original) })

	t.Setenv("GIN_MODE", gin.DebugMode)
	gin.SetMode(gin.TestMode)
	configureGinMode()
	assert.Equal(t, gin.TestMode, gin.Mode(), "explicit GIN_MODE must be left to Gin; configureGinMode must not override it")
}
