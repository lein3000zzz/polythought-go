package httpapi

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// versionDTO is the server's own build (D425).
type versionDTO struct {
	// Version is as its release was tagged, such as 0.1.2; dev for a build no release
	// stamped.
	Version string `json:"version"`
	// Commit is the full hash it was built from; empty where unknown.
	Commit string `json:"commit"`
	// Modified says the checkout had changes not committed.
	Modified bool   `json:"modified"`
	Go       string `json:"go"` // the Go toolchain it was built with
} // @name ServerVersion

// serverVersion is admin only: which build of Polythought the server runs.
//
//	@Summary	The server's version
//	@ID			getServerVersion
//	@Tags		admin
//	@Success	200	{object}	versionDTO
//	@Failure	401	{object}	errorBody	"unauthenticated"
//	@Failure	403	{object}	errorBody	"forbidden: not an admin"
//	@Security	SessionCookie
//	@Security	APIToken
//	@Router		/admin/version [get]
func (s *Server) serverVersion(ctx context.Context, c *app.RequestContext) {
	p, _ := principal(c)
	if !p.User.IsAdmin() {
		s.fail(ctx, c, domain.ErrForbidden)
		return
	}

	c.JSON(http.StatusOK, versionDTO{Version: s.build.Version, Commit: s.build.Commit, Modified: s.build.Modified, Go: s.build.Go})
}

// AppCompatibility is the level of the API the companion app is built against. An app
// built for a level higher than the server's asks its user to update the server. Raise it
// by one with each change to the API that an app built for the level before could not
// use, such as a new route the app needs or a changed answer. Never lower it.
const AppCompatibility = 1

// publicVersionDTO is what anyone may know of the server's version, for the companion app
// to tell whether it can work with it.
type publicVersionDTO struct {
	// Version is as its release was tagged, such as 0.1.2; dev for a build no release
	// stamped.
	Version string `json:"version"`
	// Compatibility is the level of the API apps are built against, from 1.
	Compatibility int `json:"compatibility"`
} // @name PublicVersion

// publicVersion is the server's version and its level for the companion app, with no
// sign-in.
//
//	@Summary	The server's version, for apps
//	@ID			getPublicVersion
//	@Tags		meta
//	@Success	200	{object}	publicVersionDTO
//	@Router		/version [get]
func (s *Server) publicVersion(_ context.Context, c *app.RequestContext) {
	c.JSON(http.StatusOK, publicVersionDTO{Version: s.build.Version, Compatibility: AppCompatibility})
}
