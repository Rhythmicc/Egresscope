from __future__ import annotations

from pydantic import BaseModel, Field, field_validator


class LoginRequest(BaseModel):
    username: str = Field(min_length=1, max_length=80)
    password: str = Field(min_length=1, max_length=512)


class ChangePasswordRequest(BaseModel):
    currentPassword: str = Field(min_length=1, max_length=512)
    newPassword: str = Field(min_length=12, max_length=512)


class StrategySelectRequest(BaseModel):
    name: str = Field(min_length=1, max_length=300)
    reconnect: bool = True


class DeviceAliasesRequest(BaseModel):
    aliases: dict[str, str] = Field(default_factory=dict)


class CreateUserRequest(BaseModel):
    username: str = Field(min_length=3, max_length=64)
    password: str = Field(min_length=12, max_length=512)
    role: str = "viewer"
    allowedDevices: list[str] = Field(default_factory=list, max_length=256)


class UpdateUserRequest(BaseModel):
    password: str | None = Field(default=None, min_length=12, max_length=512)
    role: str | None = None
    allowedDevices: list[str] | None = Field(default=None, max_length=256)


class SubscriptionRequest(BaseModel):
    name: str = Field(min_length=1, max_length=120)
    url: str = Field(min_length=8, max_length=4096)
    interval: int = Field(default=21600, ge=900, le=2_592_000)
    enabled: bool = True
    # 链接是否可重复访问：False=一次性（默认，导入后不自动轮询），True=可重复（允许自动刷新）。
    urlRepeatable: bool = False


class SubscriptionUpdateRequest(BaseModel):
    name: str | None = Field(default=None, min_length=1, max_length=120)
    url: str | None = Field(default=None, min_length=8, max_length=4096)
    interval: int | None = Field(default=None, ge=900, le=2_592_000)
    enabled: bool | None = None
    urlRepeatable: bool | None = None


class ComboRequest(BaseModel):
    name: str = Field(min_length=1, max_length=120)
    subscriptionIds: list[str] = Field(min_length=1, max_length=20)
    prefixMode: str = Field(default="provider", pattern="^(provider|auto)$")

    @field_validator("subscriptionIds")
    @classmethod
    def validate_subscription_ids(cls, values: list[str]) -> list[str]:
        normalized = list(dict.fromkeys(str(value).strip() for value in values if str(value).strip()))
        if not normalized:
            raise ValueError("组合至少需要选择一个订阅")
        return normalized


class ComboUpdateRequest(BaseModel):
    name: str | None = Field(default=None, min_length=1, max_length=120)
    subscriptionIds: list[str] | None = Field(default=None, min_length=1, max_length=20)
    prefixMode: str | None = Field(default=None, pattern="^(provider|auto)$")

    @field_validator("subscriptionIds")
    @classmethod
    def validate_subscription_ids(cls, values: list[str] | None) -> list[str] | None:
        if values is None:
            return None
        normalized = list(dict.fromkeys(str(value).strip() for value in values if str(value).strip()))
        if not normalized:
            raise ValueError("组合至少需要选择一个订阅")
        return normalized


class NodeRenameRule(BaseModel):
    pattern: str = Field(min_length=1, max_length=240)
    replacement: str = Field(default="", max_length=240)


class SubscriptionFilterRequest(BaseModel):
    includeRegex: str = Field(default="", max_length=240)
    excludeRegex: str = Field(default="", max_length=240)
    excludeKeywords: list[str] = Field(default_factory=list, max_length=64)
    renameRules: list[NodeRenameRule] = Field(default_factory=list, max_length=32)
    source: str = Field(default="manual", pattern="^(manual|ai)$")

    @field_validator("excludeKeywords")
    @classmethod
    def validate_filter_keywords(cls, values: list[str]) -> list[str]:
        normalized = list(dict.fromkeys(value.strip() for value in values if value.strip()))
        if any(len(value) > 80 for value in normalized):
            raise ValueError("每个排除关键词最多 80 个字符")
        return normalized


class SubscriptionAIAnalyzeRequest(BaseModel):
    instruction: str = Field(default="", max_length=1000)


class AISettingsRequest(BaseModel):
    provider: str = Field(pattern="^(deepseek|openrouter)$")
    model: str = Field(min_length=1, max_length=200)
    apiKey: str | None = Field(default=None, min_length=8, max_length=4096)
    clearApiKey: bool = False


class TrafficAnomalySettingsRequest(BaseModel):
    enabled: bool
    autonomous: bool
    thresholdBytes: int = Field(ge=100 * 1024**2, le=10 * 1024**4)
    actionPolicy: str = Field(pattern="^(ai|block|direct|alert)$")
    cooldownSeconds: int = Field(ge=300, le=7 * 86400)
    protectedTargets: list[str] = Field(default_factory=list, max_length=128)


class TrafficAnomalyResolveRequest(BaseModel):
    decision: str = Field(pattern="^(direct|block|dismiss)$")


class RuleSetRequest(BaseModel):
    name: str = Field(min_length=1, max_length=120)
    url: str = Field(min_length=8, max_length=2048)
    policy: str = Field(min_length=1, max_length=300)
    enabled: bool = True
    interval: int = Field(default=86400, ge=300, le=2_592_000)
    behavior: str = Field(default="classical", pattern="^(classical|domain|ipcidr)$")
    format: str = Field(default="text", pattern="^(text|yaml|mrs)$")


class RuleSetUpdateRequest(BaseModel):
    name: str | None = Field(default=None, min_length=1, max_length=120)
    url: str | None = Field(default=None, min_length=8, max_length=2048)
    policy: str | None = Field(default=None, min_length=1, max_length=300)
    enabled: bool | None = None
    interval: int | None = Field(default=None, ge=300, le=2_592_000)
    behavior: str | None = Field(default=None, pattern="^(classical|domain|ipcidr)$")
    format: str | None = Field(default=None, pattern="^(text|yaml|mrs)$")


class RuleMoveRequest(BaseModel):
    direction: str = Field(pattern="^(up|down)$")


class RuleSetReorderRequest(BaseModel):
    ids: list[str] = Field(min_length=1, max_length=500)


class CustomRuleRequest(BaseModel):
    content: str = Field(min_length=3, max_length=4096)
    placement: str = Field(default="before", pattern="^(before|after)$")
    note: str = Field(default="", max_length=300)


class CustomRuleUpdateRequest(BaseModel):
    content: str | None = Field(default=None, min_length=3, max_length=4096)
    placement: str | None = Field(default=None, pattern="^(before|after)$")
    note: str | None = Field(default=None, max_length=300)
    enabled: bool | None = None


class GitHubSyncRequest(BaseModel):
    repo: str = Field(default="", max_length=200)
    branch: str = Field(default="", max_length=200)
    path: str = Field(default="", max_length=500)
    token: str | None = Field(default=None, min_length=1, max_length=512)


class SmartResetRequest(BaseModel):
    group: str = Field(default="", max_length=300)


class AgentAccessUpdateRequest(BaseModel):
    enabled: bool | None = None
    allowHighRisk: bool | None = None
    autoRollback: bool | None = None


class G94BootstrapRequest(BaseModel):
    installScriptUrl: str = Field(min_length=8, max_length=4096)
    name: str = Field(default="G94 Cloud", min_length=1, max_length=120)
    tunnelEnabled: bool = True
    activateGateway: bool = True


class G94SettingsRequest(BaseModel):
    enabled: bool = True
    tunnelEnabled: bool = True
    apiBaseUrl: str = Field(default="https://www.g94cloud.com", min_length=8, max_length=512)
    gatewayUrl: str = Field(default="wss://frp.g94cloud.com/tunnel", min_length=6, max_length=512)
    nexusUuid: str = Field(default="", max_length=128)
    nexusSecret: str | None = Field(default=None, max_length=512)
    subscriptionUrl: str | None = Field(default=None, max_length=4096)


class RouteTraceRequest(BaseModel):
    target: str = Field(min_length=1, max_length=512)
    network: str = Field(default="tcp", max_length=8)
    port: int = Field(default=0, ge=0, le=65535)
    sourceIp: str = Field(default="", max_length=64)
    process: str = Field(default="", max_length=128)
