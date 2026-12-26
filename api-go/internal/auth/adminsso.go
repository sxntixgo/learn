package auth

// Admin-facing single sign-on settings: GET/PUT /api/v1/admin/sso and POST
// /api/v1/admin/sso/test (design §5's instance:settings pair, gokit ssoconfig
// behind them). The whole point of routing through the Manager is that a save
// swaps the live provider in-process — this package therefore never holds a
// provider or copies settings; View()/Provider() are asked per request.
//
// What stays deliberately out here: no field validation (ssoconfig owns it,
// and its *ValidationError names the offending field without ever quoting a
// value); no discovery (Update probes before enabling, Test is the dry run of
// that same probe); no audit write (ssoconfig records sso.settings.changed
// with changed field NAMES only). Saving an empty client_secret is refused by
// ssoconfig as a 400 — clearing a secret means disabling SSO, not blanking a
// form field. When OIDC_ISSUER configures SSO from the environment, env wins:
// View reports source=env and PUT answers 409 rather than write a row nobody
// reads. Without APP_SECRET there is no Manager to construct at boot: with SSO set
// through the environment the routes answer as they would under a Manager (the
// view, and 409 for changes), and without it all three answer 404 saying so.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	goidc "github.com/sxntixgo/gokit/oidc"
	"github.com/sxntixgo/gokit/ssoconfig"

	"github.com/sxntixgo/learn/api-go/internal/httpx"
	"github.com/sxntixgo/learn/api-go/internal/policy"
)

// ssoSettingsUnavailable is the 404's whole message; naming APP_SECRET tells
// an operator what to set, which a bare router-level 404 would not.
const ssoSettingsUnavailable = "in-app SSO settings are unavailable: APP_SECRET is not configured on this instance"

func registerSSOAdminRoutes(rt *httpx.Router, d *loginDeps) {
	// resolve defaults to deny: routes mounted without wiring get no admin.
	resolve := d.ssoActor
	if resolve == nil {
		resolve = func(*http.Request) (policy.Actor, error) { return policy.Actor{Anonymous: true}, nil }
	}

	guard := func(w http.ResponseWriter, r *http.Request, action string) (policy.Actor, bool) {
		actor, err := resolve(r) // fresh roles, same rule as every admin route (§13)
		if err != nil {          // never decide from a half-read identity
			httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, "Failed to resolve the actor."))
			return policy.Actor{}, false
		}
		if !policy.Can(actor, action, policy.Resource{}) {
			httpx.WriteMessage(w, http.StatusForbidden, "Forbidden")
			return policy.Actor{}, false
		}
		return actor, true
	}

	rt.GET("/api/v1/admin/sso", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := guard(w, r, "instance:settings:read"); !ok {
			return
		}
		if d.ssoMgr == nil {
			env := SSOEnvSettings()
			if !env.Enabled {
				httpx.WriteMessage(w, http.StatusNotFound, ssoSettingsUnavailable)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, ssoconfig.View{
				Source: ssoconfig.SourceEnv, Enabled: true, Issuer: env.Issuer, ClientID: env.ClientID,
				ButtonLabel: env.ButtonLabel, Scopes: env.Scopes, HasSecret: true, RedirectURL: SSORedirectURL(),
			})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, d.ssoMgr.View()) // has_secret; never the secret
	})

	rt.PUT("/api/v1/admin/sso", func(w http.ResponseWriter, r *http.Request) {
		actor, ok := guard(w, r, "instance:settings:update")
		if !ok {
			return
		}
		if d.ssoMgr == nil {
			writeNoSSOManager(w)
			return
		}
		var patch ssoconfig.Patch
		raw, err := json.Marshal(httpx.BodyOf(r).Value) // the middleware already parsed (and capped) the body
		if err == nil {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields() // the contract's additionalProperties: false
			err = dec.Decode(&patch)
		}
		if err != nil {
			httpx.WriteJSON(w, http.StatusBadRequest, fieldError{Field: "body", Reason: "request body must be a JSON object of SSO settings"})
			return
		}
		view, err := d.ssoMgr.Update(r.Context(), actor.ID, patch)
		if err != nil {
			writeSSOUpdateError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, view)
	})

	rt.POST("/api/v1/admin/sso/test", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := guard(w, r, "instance:settings:update"); !ok {
			return
		}
		if d.ssoMgr == nil {
			writeNoSSOManager(w)
			return
		}
		issuer, _ := bodyFields(httpx.BodyOf(r))["issuer"].(string)
		if strings.TrimSpace(issuer) == "" {
			httpx.WriteMessage(w, http.StatusBadRequest, "issuer is required.")
			return
		}
		meta, err := d.ssoMgr.Test(r.Context(), issuer)
		if err != nil { // the same discovery a save runs; nothing was changed
			writeSSOUpdateError(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, struct {
			OK                    bool   `json:"ok"`
			AuthorizationEndpoint string `json:"authorization_endpoint"`
		}{true, meta.AuthorizationEndpoint})
	})
}

// writeNoSSOManager refuses a change where nothing can be saved: the
// environment decides (409), or there is no APP_SECRET to save under (404).
func writeNoSSOManager(w http.ResponseWriter) {
	if SSOEnvSettings().Enabled {
		writeSSOUpdateError(w, ssoconfig.ErrManagedByEnv)
		return
	}
	httpx.WriteMessage(w, http.StatusNotFound, ssoSettingsUnavailable)
}

// fieldError is the contract's SsoFieldError: names the refused field without
// quoting values — one of them may be the client secret.
type fieldError struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

// writeSSOUpdateError maps a Manager failure to its wire shape: the admin's
// own field back to them (400), environment management as a conflict (409),
// an issuer that will not answer discovery as a bad gateway (502, nothing was
// saved), and anything else — store failures — through the shared 500 path.
func writeSSOUpdateError(w http.ResponseWriter, err error) {
	var ve *ssoconfig.ValidationError
	switch {
	case errors.As(err, &ve):
		httpx.WriteJSON(w, http.StatusBadRequest, fieldError{Field: ve.Field, Reason: ve.Reason})
	case errors.Is(err, ssoconfig.ErrManagedByEnv):
		httpx.WriteMessage(w, http.StatusConflict, "SSO is managed by environment variables on this instance.")
	case errors.Is(err, goidc.ErrDiscovery):
		httpx.WriteMessage(w, http.StatusBadGateway, err.Error())
	default:
		httpx.WriteError(w, httpx.NewFrameworkError(http.StatusInternalServerError, err.Error()))
	}
}
