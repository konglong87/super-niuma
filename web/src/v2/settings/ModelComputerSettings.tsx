import { settingsValue, type GlobalSettingsDraft } from "./globalSettingsDraft";
import { useGlobalSettingsText } from "./globalSettingsCopy";
import { COMPUTER_USE_ROUTES } from "./modelSettingsConstants";
import { stringValue } from "./modelSettingsFields";
import { SettingsSaveBar } from "./SettingsSaveBar";
import { useAutoSave } from "./useAutoSave";

type ComputerUseRouteOption = { provider: string; model: string; label: string; inheritedModel: boolean };

function routeMatches(route: unknown, provider: string, model: string): boolean {
  if (!route || typeof route !== "object") return false;
  const entry = route as Record<string, unknown>;
  return stringValue(entry.provider) === provider && stringValue(entry.model) === model;
}

export function ComputerUseRouting({ draft, providers }: { draft: GlobalSettingsDraft; providers: unknown[] }) {
  const t = useGlobalSettingsText();
  const { auto, pending } = useAutoSave(draft);
  const primaryModel = stringValue(settingsValue(draft.doc, ["model"]));
  const routeValue = settingsValue(draft.doc, COMPUTER_USE_ROUTES);
  const routes = Array.isArray(routeValue) ? routeValue : [];
  const options: ComputerUseRouteOption[] = [];
  if (primaryModel) options.push({ provider: "primary", model: primaryModel, label: t("主模型"), inheritedModel: false });
  const seen = new Set<string>();
  providers.forEach((provider) => {
    const name = stringValue(settingsValue(provider, ["name"])).trim();
    if (!name || seen.has(name)) return;
    seen.add(name);
    const configuredModel = stringValue(settingsValue(provider, ["model"])).trim();
    const model = configuredModel || primaryModel;
    options.push({ provider: name, model, label: name, inheritedModel: !configuredModel && Boolean(model) });
  });
  const toggle = (option: ComputerUseRouteOption, enabled: boolean) => {
    const next = routes.filter((route) => !routeMatches(route, option.provider, option.model));
    if (enabled) next.push({ provider: option.provider, model: option.model });
    auto.setField(COMPUTER_USE_ROUTES, next);
  };
  const configuredCount = options.filter((option) => routes.some((route) => routeMatches(route, option.provider, option.model))).length;
  return <section>
    <p className="settings-lead">{t("桌面截图只会发给下面开启的模型，它们需要能看图；没开启的备用模型不会收到截图。")}</p>
    {options.length === 0 ? <div className="global-settings-route-empty">{t("请先在上方配置主模型或备用模型。")}</div> : <>
      <div className="global-settings-computer-routes-head"><strong>{t("已启用")} {configuredCount}/{options.length}</strong><span>{t("保存后，运行中的服务可能需要重启。")}</span></div>
      <div className="global-settings-computer-routes">{options.map((option) => {
        const checked = routes.some((route) => routeMatches(route, option.provider, option.model));
        const disabled = !option.model;
        const showModel = Boolean(option.model) && option.model !== option.label;
        const fullName = [option.label, option.model || t("未配置模型")].join(" · ");
        return <label className={`global-settings-computer-route${checked ? " checked" : ""}${disabled ? " disabled" : ""}`} key={`${option.provider}:${option.model}`} title={fullName}>
          <input type="checkbox" role="switch" aria-checked={checked} checked={checked} disabled={disabled} aria-label={`${option.label} ${option.model || t("未配置模型")}`} onChange={(event) => toggle(option, event.target.checked)} />
          <span className="global-settings-computer-route-copy">
            <strong>{option.label}</strong>
            {showModel ? <small>{option.model}</small> : null}
          </span>
          {option.inheritedModel ? <em className="global-settings-computer-route-tag">{t("继承主模型")}</em> : null}
          {disabled ? <em className="global-settings-computer-route-tag">{t("需要模型")}</em> : null}
        </label>;
      })}</div>
    </>}
    <SettingsSaveBar draft={draft} pending={pending} />
  </section>;
}
