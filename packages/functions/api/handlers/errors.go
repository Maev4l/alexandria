package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"alexandria.isnan.eu/functions/internal/domain"
)

// respondError turns a service error into the HTTP status the client can act
// on: a missing entity (404) or a state clash (409) is a normal outcome, an
// outside source that did not answer (502) is worth another try, and anything
// else is a server failure. The details of the last two must not leak, hence the
// generic fallback message.
func respondError(c *gin.Context, err error, fallback string) {
	// 404 and 409 are expected client outcomes, not faults: logging them at Error would page
	// on-call for every stale link or double-click. The others are failures.
	switch {
	case errors.Is(err, domain.ErrNotFound):
		log.Warn().Msg(err.Error())
		c.JSON(http.StatusNotFound, gin.H{"message": "Not found."})
	case errors.Is(err, domain.ErrConflict):
		log.Warn().Msg(err.Error())
		c.JSON(http.StatusConflict, gin.H{"message": "Conflict."})
	case errors.Is(err, domain.ErrUnavailable):
		log.Error().Msg(err.Error())
		c.JSON(http.StatusBadGateway, gin.H{"message": fallback})
	default:
		log.Error().Msg(err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{"message": fallback})
	}
}
