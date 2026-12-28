package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"bookkeeper-server/internal/auth"
)

const (
	sessionCookieName = "bookkeeper_session"
	userContextKey    = "bookkeeper.user"
)

// AuthService is the narrow interface required by HTTP auth handlers and middleware.
type AuthService interface {
	NeedsSetup(ctx context.Context) (bool, error)
	SetupAdmin(ctx context.Context, username, password string) (auth.Session, error)
	CreateUser(ctx context.Context, username, password, role string) (auth.User, error)
	Login(ctx context.Context, username, password string) (auth.Session, error)
	Logout(ctx context.Context, rawToken string) error
	AuthenticateSession(ctx context.Context, rawToken string) (auth.User, error)
	AuthenticateBearer(ctx context.Context, rawToken string) (auth.User, error)
	AuthenticateBasic(ctx context.Context, username, secret string) (auth.User, error)
	CreateAPIToken(ctx context.Context, userID uuid.UUID, name string) (auth.CreatedAPIToken, error)
	ListAPITokens(ctx context.Context, userID uuid.UUID) ([]auth.APIToken, error)
	DeleteAPIToken(ctx context.Context, userID, tokenID uuid.UUID) error
}

// AdminUserManager is optionally implemented by AuthService for listing, editing, and deleting users.
type AdminUserManager interface {
	ListUsers(ctx context.Context) ([]auth.User, error)
	UpdateUser(ctx context.Context, targetID uuid.UUID, in auth.UpdateUserInput) (auth.User, error)
	DeleteUser(ctx context.Context, actingUserID, targetID uuid.UUID) error
}

type authHandler struct {
	auth         AuthService
	adminUsers   AdminUserManager
	cookieSecure bool
}

func registerAuthRoutes(v1 *gin.RouterGroup, protected *gin.RouterGroup, deps Dependencies) {
	if deps.Auth == nil {
		return
	}

	h := &authHandler{
		auth:         deps.Auth,
		cookieSecure: deps.CookieSecure,
	}
	if am, ok := deps.Auth.(AdminUserManager); ok {
		h.adminUsers = am
	}

	// Public auth routes
	pub := v1.Group("/auth")
	pub.GET("/status", h.status)
	pub.POST("/setup", h.setup)
	pub.POST("/login", h.login)
	pub.POST("/logout", h.logout)

	// Authenticated auth routes
	authed := protected.Group("/auth")
	authed.GET("/me", h.me)
	authed.GET("/tokens", h.listTokens)
	authed.POST("/tokens", h.createToken)
	authed.DELETE("/tokens/:id", h.deleteToken)

	adminUsers := authed.Group("/users", requireAdmin())
	adminUsers.POST("", h.createUser)
	if h.adminUsers != nil {
		adminUsers.GET("", h.listUsers)
		adminUsers.PATCH("/:id", h.updateUser)
		adminUsers.DELETE("/:id", h.deleteUser)
	}
}

func requireAuth(authSvc AuthService) gin.HandlerFunc {
	return authMiddleware(authSvc, false)
}

func requireOPDSAuth(authSvc AuthService) gin.HandlerFunc {
	return authMiddleware(authSvc, true)
}

func authMiddleware(authSvc AuthService, basicChallenge bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()

		// 1. Session cookie (SPA)
		if rawCookie, err := c.Cookie(sessionCookieName); err == nil && rawCookie != "" {
			user, authErr := authSvc.AuthenticateSession(ctx, rawCookie)
			if authErr == nil {
				c.Set(userContextKey, user)
				c.Next()
				return
			}
		}

		// 2. Authorization header (Bearer token or HTTP Basic for OPDS / e-readers)
		if authHeader := strings.TrimSpace(c.GetHeader("Authorization")); authHeader != "" {
			if strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				rawToken := strings.TrimSpace(authHeader[len("bearer "):])
				if user, err := authSvc.AuthenticateBearer(ctx, rawToken); err == nil {
					c.Set(userContextKey, user)
					c.Next()
					return
				}
			} else if username, secret, ok := c.Request.BasicAuth(); ok {
				if user, err := authSvc.AuthenticateBasic(ctx, username, secret); err == nil {
					c.Set(userContextKey, user)
					c.Next()
					return
				}
			}
		}

		if basicChallenge {
			c.Header("WWW-Authenticate", `Basic realm="Bookkeeper OPDS"`)
		}
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
	}
}

func requireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := currentUser(c)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
			return
		}
		if !user.IsAdmin() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "admin privileges required"})
			return
		}
		c.Next()
	}
}

func currentUser(c *gin.Context) (auth.User, bool) {
	v, exists := c.Get(userContextKey)
	if !exists {
		return auth.User{}, false
	}
	u, ok := v.(auth.User)
	return u, ok
}

type credentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"`
}

type createTokenRequest struct {
	Name string `json:"name"`
}

func (h *authHandler) status(c *gin.Context) {
	needsSetup, err := h.auth.NeedsSetup(c.Request.Context())
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"needs_setup": needsSetup})
}

func (h *authHandler) setup(c *gin.Context) {
	var req credentialsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	sess, err := h.auth.SetupAdmin(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		writeAuthError(c, err)
		return
	}

	h.setSessionCookie(c, sess)
	c.JSON(http.StatusCreated, sess.User)
}

func (h *authHandler) login(c *gin.Context) {
	var req credentialsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	sess, err := h.auth.Login(c.Request.Context(), req.Username, req.Password)
	if err != nil {
		writeAuthError(c, err)
		return
	}

	h.setSessionCookie(c, sess)
	c.JSON(http.StatusOK, sess.User)
}

func (h *authHandler) logout(c *gin.Context) {
	if rawCookie, err := c.Cookie(sessionCookieName); err == nil && rawCookie != "" {
		_ = h.auth.Logout(c.Request.Context(), rawCookie)
	}
	h.clearSessionCookie(c)
	c.Status(http.StatusNoContent)
}

func (h *authHandler) me(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}
	c.JSON(http.StatusOK, user)
}

func (h *authHandler) createUser(c *gin.Context) {
	var req createUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	user, err := h.auth.CreateUser(c.Request.Context(), req.Username, req.Password, req.Role)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, user)
}

func (h *authHandler) listUsers(c *gin.Context) {
	users, err := h.adminUsers.ListUsers(c.Request.Context())
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": users})
}

func (h *authHandler) updateUser(c *gin.Context) {
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid user id")
		return
	}

	var req auth.UpdateUserInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	user, err := h.adminUsers.UpdateUser(c.Request.Context(), targetID, req)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, user)
}

func (h *authHandler) deleteUser(c *gin.Context) {
	actor, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}

	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid user id")
		return
	}

	if err := h.adminUsers.DeleteUser(c.Request.Context(), actor.ID, targetID); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *authHandler) listTokens(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}

	tokens, err := h.auth.ListAPITokens(c.Request.Context(), user.ID)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": tokens})
}

func (h *authHandler) createToken(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}

	var req createTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}

	created, err := h.auth.CreateAPIToken(c.Request.Context(), user.ID, req.Name)
	if err != nil {
		writeAuthError(c, err)
		return
	}
	c.JSON(http.StatusCreated, created)
}

func (h *authHandler) deleteToken(c *gin.Context) {
	user, ok := currentUser(c)
	if !ok {
		writeError(c, http.StatusUnauthorized, "authentication required")
		return
	}

	tokenID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid token id")
		return
	}

	if err := h.auth.DeleteAPIToken(c.Request.Context(), user.ID, tokenID); err != nil {
		writeAuthError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *authHandler) setSessionCookie(c *gin.Context, sess auth.Session) {
	maxAge := int(time.Until(sess.ExpiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(sessionCookieName, sess.Token, maxAge, "/", "", h.cookieSecure, true)
}

func (h *authHandler) clearSessionCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(sessionCookieName, "", -1, "/", "", h.cookieSecure, true)
}

func writeAuthError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrUnauthorized):
		writeError(c, http.StatusUnauthorized, "invalid credentials")
	case errors.Is(err, auth.ErrForbidden):
		writeError(c, http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrUsernameTaken), errors.Is(err, auth.ErrSetupComplete), errors.Is(err, auth.ErrLastAdmin), errors.Is(err, auth.ErrSelfDelete):
		writeError(c, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrInvalidInput):
		writeError(c, http.StatusBadRequest, err.Error())
	case errors.Is(err, auth.ErrNotFound):
		writeError(c, http.StatusNotFound, "not found")
	default:
		writeError(c, http.StatusInternalServerError, "internal server error")
	}
}
