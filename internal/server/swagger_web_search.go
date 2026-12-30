package server

// swaggerWebSearchServices godoc
// @Summary List the built-in web search services
// @Description The cards of the web search settings page. Never contains API keys; which services are enabled is in the settings document under `webSearch`.
// @Tags Runtime
// @Security ApiKeyAuth
// @Produce json
// @Success 200 {object} WebSearchServicesResponse
// @Failure 401 {object} SwaggerError
// @Router /runtime/web-search [get]
func swaggerWebSearchServices() {}

// swaggerWebSearchTest godoc
// @Summary Test one web search service with a settings draft
// @Description Sends one fixed search, or reads https://example.com, through the given service using the `webSearch` part of the draft. Masked keys are restored from the stored settings. Nothing is saved. A service failure is a 200 with ok=false and a reason.
// @Tags Runtime
// @Security ApiKeyAuth
// @Accept json
// @Produce json
// @Param body body WebSearchTestRequest true "Settings draft, service and action"
// @Success 200 {object} WebSearchTestResponse
// @Failure 400 {object} SwaggerError
// @Failure 401 {object} SwaggerError
// @Router /runtime/web-search/test [post]
func swaggerWebSearchTest() {}
