import { useI18n } from "../../lib/i18n";
import { globalSettingsText } from "./globalSettingsCopy";

const english: Record<string, string> = {
  "先添加备用连接，再切换到“电脑操作”选择可接收截图的模型。地址和密钥只需填写一次。": "Add fallback connections here, then open Computer use to choose models allowed to receive screenshots. Enter each URL and credential only once.",
  "密钥与连接说明": "Credentials and connection notes",
  "快速配置": "Quick setup",
  "高级配置": "Advanced setup",
  "模型设置分区": "Model settings sections",
  "沿用现有默认值": "Use existing defaults",
  "模型目录可访问": "Model catalog reachable",
  "对话测试成功": "Chat test succeeded",
  "对话测试失败": "Chat test failed",
  "模型目录连接失败": "Model catalog connection failed",
  "目录测试成功不代表模型支持对话、工具或看图。": "A catalog test does not verify chat, tool or vision support.",
  "测试会检查模型目录，并发送一次最小对话验证 Key 和模型，并探测是否支持工具调用，不验证看图能力。": "This test checks the model catalog and sends one minimal chat request to verify the key and model. It also probes tool calling and does not verify vision capability.",
  "模型服务": "Model service",
  "模型名称": "Model name",
  "填写服务商提供的模型 ID": "Enter the model ID from your service",
  "OpenAI 兼容服务": "OpenAI-compatible service",
  "自定义服务": "Custom service",
  "以下为配置值，不会自动探测或改写 API 协议。": "These are configuration values. The API protocol is not auto-detected or rewritten.",
  "协议与其他认证方式": "Protocol and other authentication options",
  "凭据也可能由环境变量或服务端配置提供；这里留空不代表未配置。": "Credentials may come from environment variables or server configuration; an empty field does not mean they are missing.",
  "已保存的密钥保持脱敏；留在原值时不会替换。新输入的密钥会随测试或保存请求发送到当前配置服务，请仅使用可信服务。": "Stored credentials remain masked and are retained when unchanged. Newly entered credentials are sent to the current configuration service when testing or saving; use only a trusted service.",
  "备用模型": "Fallback models",
  "电脑操作": "Computer use",
  "图片生成": "Image generation",
  "主模型": "Primary model",
  "还没有主模型": "No primary model yet",
  "填写下面的信息，或者从「添加模型服务」里选一个。": "Fill in the details below, or pick a service under \"Add a model service\".",
  "尚未测试": "Not tested",
  "Key 已保存": "Key saved",
  "测试": "Test",
  "编辑": "Edit",
  "收起": "Close",
  "会读取模型目录，再发一句最短的对话，检查 Key、模型和工具调用。": "Reads the model catalog, then sends one very short chat to check the key, the model and tool calling.",
  "出错时换谁": "Who answers on failure",
  "主模型限流、报错或连不上时，按顺序换下一个。": "When the primary model is rate limited, fails or cannot be reached, the next one answers.",
  "还没有备用模型。再添加一个服务，主模型出错时就能自动换过去。": "No fallback yet. Add another service, and it can take over when the primary model fails.",
  "自动切换": "Switch automatically",
  "管理备用模型": "Manage fallback models",
  "其他服务或自己部署的模型：填写地址、Key 和模型名。": "Any other service, or a model you host: enter its address, key and model name.",
  "去添加": "Add",
};

export function useModelSettingsText() {
  const { language } = useI18n();
  return (text: string): string => language === "en" ? english[text] ?? globalSettingsText(language, text) : text;
}
