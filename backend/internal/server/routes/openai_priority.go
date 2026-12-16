package routes

import (
	"context"
	"net/http"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// Run after composite resolution so only requests actually targeting OpenAI are gated.
type openAIPriorityStatusReader interface {
	GetOpenAIPriorityStatus(context.Context) (service.OpenAIPriorityStatus, error)
}

func openAIPriorityMiddleware(settings openAIPriorityStatusReader) gin.HandlerFunc {
	return func(c *gin.Context) {
		candidates, pool := compositePoolCandidatePlatforms(c)
		pool = pool && slices.Contains(candidates, service.PlatformOpenAI)
		if getGroupPlatform(c) != service.PlatformOpenAI && !pool {
			c.Next()
			return
		}
		key, ok := middleware.GetAPIKeyFromContext(c)
		if !ok || key.User == nil {
			c.Next()
			return
		} // Authentication owns missing-user errors.
		if key.User.OpenAIPriority {
			c.Next()
			return
		}
		status, err := settings.GetOpenAIPriorityStatus(c.Request.Context())
		if err == nil && !status.Active {
			c.Next()
			return
		}
		if pool {
			denied := append([]string(nil), service.CompositePoolDeniedPlatformsFromContext(c.Request.Context())...)
			denied = append(denied, service.PlatformOpenAI)
			allowed := make([]string, 0, len(candidates))
			for _, platform := range candidates {
				if !slices.Contains(denied, platform) {
					allowed = append(allowed, platform)
				}
			}
			if len(allowed) > 0 {
				// Establish the admitted pool before scheduling; per-attempt retries
				// must never reintroduce OpenAI for this request.
				ctx := service.WithCompositeCandidatePlatforms(c.Request.Context(), allowed)
				c.Request = c.Request.WithContext(service.WithCompositePoolDeniedPlatforms(ctx, denied))
				c.Next()
				return
			}
		}
		code, message := "openai_priority_required", "OpenAI priority guarantee mode is active. Only priority-enabled users can use OpenAI. Please try again later."
		if err != nil {
			code, message = "openai_priority_unavailable", "OpenAI priority status temporarily unavailable. Please try again later."
		}
		service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalPolicyDenied)
		c.Header("Retry-After", "5")
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"type": "service_unavailable", "code": code, "message": message}})
	}
}
