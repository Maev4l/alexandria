package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"alexandria.isnan.eu/functions/internal/domain"
)

// respondError turns a service error into the HTTP status the client can act
// on: a missing entity (404) or a state clash (409) is a normal outcome, while
// anything else is a server failure whose details must not leak, hence the
// generic fallback message.
func respondError(c *gin.Context, err error, fallback string) {
	log.Error().Msg(err.Error())
	switch {
	case errors.Is(err, domain.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"message": "Not found."})
	case errors.Is(err, domain.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"message": "Conflict."})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"message": fallback})
	}
}
