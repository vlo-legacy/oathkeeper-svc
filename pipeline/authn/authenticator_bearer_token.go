// Copyright © 2023 Ory Corp
// SPDX-License-Identifier: Apache-2.0

package authn

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/tidwall/gjson"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/trace"

	"github.com/ory/oathkeeper/driver/configuration"
	"github.com/ory/oathkeeper/helper"
	"github.com/ory/oathkeeper/pipeline"
	redisclient "github.com/ory/oathkeeper/redis"
	"github.com/ory/oathkeeper/x/header"
	"github.com/ory/x/otelx"
	"github.com/ory/x/stringsx"
	"github.com/redis/go-redis/v9"
)

func init() {
	gjson.AddModifier("this", func(json, arg string) string {
		return json
	})
}

type AuthenticatorBearerTokenFilter struct {
}

type AuthenticatorBearerTokenConfiguration struct {
	CheckSessionURL     string                      `json:"check_session_url"`
	BearerTokenLocation *helper.BearerTokenLocation `json:"token_from"`
	Prefix              string                      `json:"prefix"`
	PreserveQuery       bool                        `json:"preserve_query"`
	PreservePath        bool                        `json:"preserve_path"`
	PreserveHost        bool                        `json:"preserve_host"`
	ExtraFrom           string                      `json:"extra_from"`
	SubjectFrom         string                      `json:"subject_from"`
	ForwardHTTPHeaders  []string                    `json:"forward_http_headers"`
	SetHeaders          map[string]string           `json:"additional_headers"`
	ForceMethod         string                      `json:"force_method"`
}

func (a *AuthenticatorBearerTokenConfiguration) GetCheckSessionURL() string {
	return a.CheckSessionURL
}

func (a *AuthenticatorBearerTokenConfiguration) GetPreserveQuery() bool {
	return a.PreserveQuery
}

func (a *AuthenticatorBearerTokenConfiguration) GetPreservePath() bool {
	return a.PreservePath
}

func (a *AuthenticatorBearerTokenConfiguration) GetPreserveHost() bool {
	return a.PreserveHost
}

func (a *AuthenticatorBearerTokenConfiguration) GetForwardHTTPHeaders() []string {
	return a.ForwardHTTPHeaders
}

func (a *AuthenticatorBearerTokenConfiguration) GetSetHeaders() map[string]string {
	return a.SetHeaders
}

func (a *AuthenticatorBearerTokenConfiguration) GetForceMethod() string {
	return a.ForceMethod
}

type AuthenticatorBearerToken struct {
	c           configuration.Provider
	client      *http.Client
	redisClient *redisclient.RedisClient
	tracer      trace.Tracer

	configCache map[string]*AuthenticatorBearerTokenConfiguration
	cacheLock   sync.RWMutex
}

var _ AuthenticatorForwardConfig = new(AuthenticatorBearerTokenConfiguration)

func NewAuthenticatorBearerToken(c configuration.Provider, provider trace.TracerProvider, redisClient *redisclient.RedisClient) *AuthenticatorBearerToken {
	return &AuthenticatorBearerToken{
		c: c,
		client: &http.Client{
			Transport: otelhttp.NewTransport(
				http.DefaultTransport,
				otelhttp.WithTracerProvider(provider),
			),
		},
		redisClient: redisClient,
		tracer:      provider.Tracer("oauthkeeper/pipeline/authn"),
		configCache: make(map[string]*AuthenticatorBearerTokenConfiguration),
	}
}

func (a *AuthenticatorBearerToken) GetID() string {
	return "bearer_token"
}

func (a *AuthenticatorBearerToken) Validate(config json.RawMessage, handler string) error {
	if !a.c.AuthenticatorIsEnabled(a.GetID()) {
		return NewErrAuthenticatorNotEnabled(a)
	}

	_, err := a.Config(config, handler)
	return err
}

func (a *AuthenticatorBearerToken) Config(config json.RawMessage, handler string) (*AuthenticatorBearerTokenConfiguration, error) {
	var c AuthenticatorBearerTokenConfiguration

	configHash := sha256.Sum256(config)
	configHashStr := hex.EncodeToString(configHash[:])
	keyAuthenticator := fmt.Sprintf("%s:%s:%s", a.GetID(), handler, configHashStr)

	a.cacheLock.RLock()
	configCache := a.configCache[keyAuthenticator]
	a.cacheLock.RUnlock()

	if configCache != nil {
		return configCache, nil
	} else if err := a.c.AuthenticatorConfig(a.GetID(), config, &c); err != nil {
		return nil, NewErrAuthenticatorMisconfigured(a, err)
	}

	if len(c.ExtraFrom) == 0 {
		c.ExtraFrom = "extra"
	}

	if len(c.SubjectFrom) == 0 {
		c.SubjectFrom = "sub"
	}

	// Add Authorization and Cookie headers for backward compatibility
	c.ForwardHTTPHeaders = append(c.ForwardHTTPHeaders, []string{header.Authorization}...)

	a.cacheLock.Lock()
	a.configCache[keyAuthenticator] = &c
	a.cacheLock.Unlock()
	return &c, nil
}

func (a *AuthenticatorBearerToken) Authenticate(r *http.Request, session *AuthenticationSession, config json.RawMessage, _ pipeline.Rule, handler string) (err error) {
	ctx, span := a.tracer.Start(r.Context(), "pipeline.authn.AuthenticatorBearerToken.Authenticate")
	defer otelx.End(span, &err)
	r = r.WithContext(ctx)

	cf, err := a.Config(config, handler)
	if err != nil {
		return err
	}

	token := helper.BearerTokenFromRequest(r, cf.BearerTokenLocation)
	if token == "" || !strings.HasPrefix(token, cf.Prefix) {
		return errors.WithStack(ErrAuthenticatorNotResponsible)
	}

	body := json.RawMessage{}
	var sessionResponse Session
	sessionTokenValue, err := a.redisClient.Get(ctx, redisclient.VLOSessionTokenKeyPrefix+token).Result()
	fmt.Printf("Session token key: key: %s\n - value: %s\n", redisclient.VLOSessionTokenKeyPrefix+token, sessionTokenValue)
	if err == redis.Nil || err != nil {
		fmt.Printf("Session token key not found or error: %v\n", err)
		body, err = forwardRequestToSessionStore(a.client, r, cf)
		if err != nil {
			return err
		}

		if err := json.Unmarshal(body, &sessionResponse); err != nil {
			return err // handle error
		}

		sessionBytes, err := json.Marshal(sessionResponse)
		if err == nil {
			setCmd := a.redisClient.Set(ctx, redisclient.VLOSessionTokenKeyPrefix+token, sessionBytes, time.Hour*24)
			if setCmd.Err() != nil {
				fmt.Printf("Failed to set session token in Redis: %v\n", setCmd.Err())
			}
		}

	} else {
		fmt.Printf("Session token key found: %s\n", sessionTokenValue)
		body = []byte(sessionTokenValue)
		if err := json.Unmarshal(body, &sessionResponse); err != nil {
			return err // handle error
		}
	}

	var (
		subject string
		extra   map[string]interface{}

		subjectRaw = []byte(stringsx.Coalesce(gjson.GetBytes(body, cf.SubjectFrom).Raw, "null"))
		extraRaw   = []byte(stringsx.Coalesce(gjson.GetBytes(body, cf.ExtraFrom).Raw, "null"))
	)

	if err = json.Unmarshal(subjectRaw, &subject); err != nil {
		return helper.ErrForbidden.WithReasonf("The configured subject_from GJSON path returned an error on JSON output: %s", err.Error()).WithDebugf("GJSON path: %s\nBody: %s\nResult: %s", cf.SubjectFrom, body, subjectRaw).WithTrace(err)
	}

	if err = json.Unmarshal(extraRaw, &extra); err != nil {
		return helper.ErrForbidden.WithReasonf("The configured extra_from GJSON path returned an error on JSON output: %s", err.Error()).WithDebugf("GJSON path: %s\nBody: %s\nResult: %s", cf.ExtraFrom, body, extraRaw).WithTrace(err)
	}

	session.Subject = subject
	session.Extra = extra
	return nil
}
