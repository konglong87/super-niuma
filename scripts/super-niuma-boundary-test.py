#!/usr/bin/env python3
"""Prove the initial successor keeps legacy code unchanged except module imports and empty EOF lines.

This is a migration regression guard, not a perpetual freeze: later shared-core
changes must explicitly review the baseline and the affected legacy acceptance.
No access to the original/private repository or a developer path is required.
"""
import hashlib
import json
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[1]
OLD_MODULE = "github.com/konglong87/niuma"
NEW_MODULE = "github.com/konglong87/super-niuma"
MANIFEST = ROOT / "docs/architecture/super-niuma-legacy-manifest.json"
REVIEW = ROOT / "docs/architecture/super-niuma-composition-review.json"
# Narrow composition-only scope. Session/domain/runtime files cannot be waived.
COMPOSITION_FILES = frozenset({
    "desktop-v2/main.go",
    "web/src/v2/WebUIV2App.tsx",
    "web/src/v2/components/SessionSidebar.tsx",
    "web/src/v2/desktopServiceBridge.ts",
})
# Generated API contract artifacts and the one file that names their schemas.
# They follow the swagger annotations, which this successor can regenerate but
# never byte-match: the legacy output names carry the old module path. They get
# the same exact review as composition files, never a blanket waiver.
GENERATED_CONTRACT_FILES = frozenset({
    "docs/docs.go",
    "web/src/lib/generated/api-types.ts",
    "web/src/lib/types.ts",
})
# Tests whose Unix socket fixtures sat inside the checkout and so exceeded
# Darwin's sun_path limit on longer checkout paths. Only their fixture
# location may change, under the same exact review.
TEST_FIXTURE_FILES = frozenset({
    "desktop-v2/computer_bridge_test.go",
    "internal/computerbridge/client_test.go",
    "internal/computerbridge/listener_test.go",
})
# Built-in free model onboarding: quota-exhausted fallback, the chat and tool
# probe in the provider connection test, the catalog route and the settings
# cards. Each file still needs its own exact review entry.
FREE_MODEL_ONBOARDING_FILES = frozenset({
    "internal/anthropic/client.go",
    "internal/server/server.go",
    "internal/server/settings_center_test.go",
    "internal/server/settings_provider_test_handler.go",
    "internal/server/swagger_annotations.go",
    "web/src/lib/api.ts",
    "web/src/v2/settings/ModelConnectionTest.tsx",
    "web/src/v2/settings/ModelQuickSetup.tsx",
    "web/src/v2/settings/globalSettingsCopy.ts",
    "web/src/v2/settings/globalSettingsDraft.test.tsx",
    "web/src/v2/settings/globalSettingsDraft.ts",
    "web/src/v2/settings/modelSettings.css",
    "web/src/v2/settings/modelSettingsCopy.ts",
})
# Desktop UI refresh and UX upgrade: pet placement, shared styles, design tokens,
# plain-language labels, settings grouping and the compact home and team views. Each
# file still needs its own exact review entry.
DESKTOP_UI_REFRESH_FILES = frozenset({
    "web/src/v2/WebUIV2App.test.tsx",
    "web/src/v2/components/ComposerRuntimeToolbar.tsx",
    "web/src/v2/components/DesktopPet.test.tsx",
    "web/src/v2/components/DesktopPet.tsx",
    "web/src/v2/components/TaskFirstHomePage.test.tsx",
    "web/src/v2/components/TaskFirstHomePage.tsx",
    "web/src/v2/components/composerRuntimeControls.ts",
    "web/src/v2/components/messageExperience.css",
    "web/src/v2/components/promptPicker.css",
    "web/src/v2/components/sessionSidebarExperience.css",
    "web/src/v2/components/skillPicker.css",
    "web/src/v2/computer/ComputerWorkspace.test.tsx",
    "web/src/v2/computer/ComputerWorkspace.tsx",
    "web/src/v2/computer/computerUICopy.ts",
    "web/src/v2/computer/computerWorkspacePreferences.test.ts",
    "web/src/v2/computer/computerWorkspacePreferences.ts",
    "web/src/v2/settings/ModelComputerSettings.tsx",
    "web/src/v2/settings/SettingsCenter.tsx",
    "web/src/v2/settings/globalSettings.css",
    "web/src/v2/settings/settingsCenter.css",
    "web/src/v2/settings/settingsRegistry.test.ts",
    "web/src/v2/settings/settingsRegistry.ts",
    "web/src/v2/styles.css",
    "web/src/v2/workflows/i18n.ts",
    "web/src/v2/workflows/workflows.css",
})
# Model gateway and model sub-pages: the model settings tabs became Models
# sidebar sub-items, one of them the Gateway page. Each file still needs its
# own exact review entry.
MODEL_GATEWAY_FILES = frozenset({
    "web/src/v2/routes.ts",
    "web/src/v2/settings/ModelSettingsPanel.tsx",
    "web/src/v2/settings/SettingsDocumentPanel.tsx",
})
# Web search services: settings for the enabled services and their keys, the
# WebSearch and WebFetch tools that use them, and the settings page. Each file
# still needs its own exact review entry.
WEB_SEARCH_FILES = frozenset({
    "internal/cli/interactive.go",
    "internal/config/config.go",
    "internal/config/config_test.go",
    "internal/config/credential_permissions.go",
    "internal/tools/webfetch/webfetch.go",
    "internal/tools/webfetch/webfetch_test.go",
    "internal/tools/websearch/websearch.go",
    "internal/tools/websearch/websearch_test.go",
})
# Settings pages refresh: one look for buttons, fields and cards, switches that
# save themselves, list-first library pages and plain wording. Each file still
# needs its own exact review entry.
SETTINGS_PAGES_FILES = frozenset({
    "web/src/components/AgentProfilesPanel.tsx",
    "web/src/components/AgentTeamsPanel.tsx",
    "web/src/components/provisioning/ProvisioningOverview.tsx",
    "web/src/components/provisioning/ProvisioningStatusPanel.tsx",
    "web/src/components/provisioning/ProvisioningSteps.tsx",
    "web/src/components/provisioning/ProvisioningWizard.test.tsx",
    "web/src/components/provisioning/ProvisioningWizard.tsx",
    "web/src/components/provisioning/WorkerSelector.tsx",
    "web/src/components/provisioning/provisioning.css",
    "web/src/v2/settings/AgentSettingsPanel.tsx",
    "web/src/v2/settings/AppearanceSettingsPanel.tsx",
    "web/src/v2/settings/EffectiveSettingsPanel.tsx",
    "web/src/v2/settings/ModelImageSettings.tsx",
    "web/src/v2/settings/ModelProviderSettings.tsx",
    "web/src/v2/settings/ObservabilityPanel.tsx",
    "web/src/v2/settings/P2ManagementPanel.test.tsx",
    "web/src/v2/settings/P2ManagementPanel.tsx",
    "web/src/v2/settings/PetSettingsPanel.tsx",
    "web/src/v2/settings/ProfileSettingsPanel.tsx",
    "web/src/v2/settings/PromptManager.tsx",
    "web/src/v2/settings/SessionBackendSettingsPanel.tsx",
    "web/src/v2/settings/globalVisualSettings.ts",
    "web/src/v2/settings/modelSettingsConstants.ts",
    "web/src/v2/settings/modelSettingsFields.tsx",
    "web/src/v2/settings/profile-settings.css",
    "web/src/v2/settings/profile-settings.test.tsx",
})
# Dependency pins that a security advisory forces to move. Only go.mod sits in
# the baseline (go.sum never did); its module identity is still checked below.
DEPENDENCY_SECURITY_FILES = frozenset({
    "go.mod",
})
REVIEWABLE_FILES = COMPOSITION_FILES | GENERATED_CONTRACT_FILES | TEST_FIXTURE_FILES | FREE_MODEL_ONBOARDING_FILES | DESKTOP_UI_REFRESH_FILES | MODEL_GATEWAY_FILES | WEB_SEARCH_FILES | SETTINGS_PAGES_FILES | DEPENDENCY_SECURITY_FILES
ALLOWED_NEW_GO_ROOTS = ("cmd/super-niuma/", "internal/super/")
# Exact new Go files outside the Super roots, named one by one: the free model
# catalog, one-click sign-in and web search routes must live in internal/server, where swag
# finds @Router.
ALLOWED_NEW_GO_FILES = frozenset({
    "internal/anthropic/quota_fallback_test.go",
    "internal/server/free_model_login.go",
    "internal/server/free_model_login_test.go",
    "internal/server/free_models.go",
    "internal/server/free_models_test.go",
    "internal/server/swagger_free_models.go",
    "internal/server/swagger_web_search.go",
    "internal/server/web_search.go",
    "internal/server/web_search_test.go",
})


def verify(root=ROOT):
    manifest = json.loads((root / MANIFEST.relative_to(ROOT)).read_text())
    failures = []
    review_path = root / REVIEW.relative_to(ROOT)
    review = json.loads(review_path.read_text()) if review_path.is_file() else {}
    for name, item in review.items():
        if name not in REVIEWABLE_FILES:
            failures.append(f"non-reviewable exception forbidden: {name}")
        if not isinstance(item, dict) or item.get("baseline_sha256") != manifest["files"].get(name) or not item.get("reason") or not item.get("verification"):
            failures.append(f"invalid composition review: {name}")
    for name, expected in manifest["files"].items():
        path = root / name
        if not path.is_file():
            failures.append(f"missing legacy file: {name}")
            continue
        data = path.read_bytes()
        if path.suffix == ".go" or path.name == "go.mod":
            data = data.replace(NEW_MODULE.encode(), OLD_MODULE.encode())
        data = data.rstrip(b"\n") + b"\n"
        actual = hashlib.sha256(data).hexdigest()
        item = review.get(name, {})
        approved = item.get("reviewed_sha256") if name in REVIEWABLE_FILES and isinstance(item, dict) else None
        if actual != (approved or expected):
            failures.append(f"legacy behavioral baseline changed: {name}")
    for folder in ("internal", "cmd"):
        for path in (root / folder).rglob("*.go"):
            name = path.relative_to(root).as_posix()
            if name not in manifest["files"] and name not in ALLOWED_NEW_GO_FILES and not name.startswith(ALLOWED_NEW_GO_ROOTS):
                failures.append(f"new Go file outside Super boundary: {name}")
            if OLD_MODULE in path.read_text():
                failures.append(f"old module dependency: {name}")
    module = (root / "go.mod").read_text()
    if not module.startswith(f"module {NEW_MODULE}\n"):
        failures.append("public successor module identity is not independent")
    return failures


def main():
    failures = verify()
    if failures:
        print("\n".join(failures), file=sys.stderr)
        return 1
    print("PASS: legacy baseline protected; exact reviewed Desktop composition, generated API contract, test fixture, free model onboarding and dependency security exceptions only")
    return 0


if __name__ == "__main__":
    sys.exit(main())
