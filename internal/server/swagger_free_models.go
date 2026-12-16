package server

// swaggerFreeModels godoc
// @Summary List the built-in free model providers
// @Description Read-only snapshot embedded at build time (no online update). Every catalog field is returned unchanged; `unverified` is derived: true when status is not ok, openai_compatible is not supported, the recommended model is null, or its tool_calling is not supported. The catalog never contains API keys.
// @Tags Runtime
// @Security ApiKeyAuth
// @Produce json
// @Success 200 {object} FreeModelsResponse
// @Failure 401 {object} SwaggerError
// @Failure 500 {object} SwaggerError
// @Router /runtime/free-models [get]
func swaggerFreeModels() {}

// swaggerFreeModelLoginStart godoc
// @Summary Start a one-click sign-in for a free model provider
// @Description Only for providers whose catalog entry has `login` (OAuth PKCE offered by the provider to third-party apps). Opens a localhost callback listener and returns the provider's authorize URL for the UI to open in the system browser. A new sign-in for the same provider replaces the previous one. Expires after 10 minutes.
// @Tags Runtime
// @Security ApiKeyAuth
// @Produce json
// @Param slug path string true "Provider slug"
// @Success 200 {object} FreeModelLoginStart
// @Failure 400 {object} SwaggerError
// @Failure 401 {object} SwaggerError
// @Failure 404 {object} SwaggerError
// @Router /runtime/free-models/{slug}/login [post]
func swaggerFreeModelLoginStart() {}

// swaggerFreeModelLoginStatus godoc
// @Summary Read the outcome of a one-click sign-in
// @Description status is pending, success or failed (reason: denied, exchange_failed, network, expired). On success the user's API key is returned once and the sign-in is then removed.
// @Tags Runtime
// @Security ApiKeyAuth
// @Produce json
// @Param id path string true "Sign-in id"
// @Success 200 {object} FreeModelLoginStatus
// @Failure 401 {object} SwaggerError
// @Failure 404 {object} SwaggerError
// @Router /runtime/free-models/login/{id} [get]
func swaggerFreeModelLoginStatus() {}

// swaggerFreeModelLoginCancel godoc
// @Summary Cancel a one-click sign-in
// @Tags Runtime
// @Security ApiKeyAuth
// @Param id path string true "Sign-in id"
// @Success 204
// @Failure 401 {object} SwaggerError
// @Router /runtime/free-models/login/{id} [delete]
func swaggerFreeModelLoginCancel() {}
