<template>
  <SettingsSection
    id="settings-smtp-relays"
    :title="t('admin.settings.smtp.relays.title')"
    :description="t('admin.settings.smtp.relays.description')"
  >
    <template #actions>
      <UButton
        color="primary"
        variant="soft"
        icon="i-lucide-plus"
        :disabled="disabled || relays.length >= 20"
        @click="addRelay"
      >
        {{ t("admin.settings.smtp.relays.addRelay") }}
      </UButton>
    </template>

    <SettingPanel hide-summary>
      <SettingGroup>
        <SettingRow
          wide-control
          :label="t('admin.settings.smtp.relays.dispatchStrategy')"
          :hint="t('admin.settings.smtp.relays.dispatchStrategyHint')"
          :on="true"
          :in-summary="false"
        >
          <template #control>
            <Select
              :model-value="strategy"
              :options="strategyOptions"
              class="w-full sm:w-96"
              @update:model-value="onStrategyChange"
            />
          </template>
        </SettingRow>

        <!-- Primary SMTP Live Health Banner -->
        <div
          v-if="primaryStatus"
          class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-gray-200/80 bg-gray-50/70 px-4 py-3 dark:border-dark-700/80 dark:bg-dark-900/50"
        >
          <div class="flex flex-wrap items-center gap-2.5">
            <span class="text-sm font-medium text-gray-900 dark:text-gray-100">
              {{ t("admin.settings.smtp.relays.primaryHealthTitle") }}
            </span>
            <span class="font-mono text-xs text-gray-500 dark:text-gray-400">
              {{ primaryStatus.host }}:{{ primaryStatus.port }}
            </span>
            <UBadge :color="statusBadgeColor(primaryStatus)" variant="subtle" size="sm">
              {{ statusBadgeLabel(primaryStatus) }}
            </UBadge>
          </div>
          <div class="flex flex-wrap items-center gap-3 text-xs text-gray-500 dark:text-gray-400">
            <span>
              {{
                t("admin.settings.smtp.relays.statusMetrics", {
                  sent: primaryStatus.sent_last_hour,
                  failed: primaryStatus.failed_last_hour,
                })
              }}
            </span>
            <span
              v-if="primaryStatus.cooldown_until"
              class="font-medium text-amber-600 dark:text-amber-400"
            >
              {{
                t("admin.settings.smtp.relays.cooldownUntil", {
                  time: formatCooldownTime(primaryStatus.cooldown_until),
                })
              }}
              <template v-if="primaryStatus.last_error_class">
                ({{ primaryStatus.last_error_class }})
              </template>
            </span>
          </div>
        </div>

        <!-- Empty State -->
        <div
          v-if="relays.length === 0"
          class="rounded-xl border border-dashed border-gray-300/90 bg-gray-50/50 px-5 py-6 text-center dark:border-dark-700 dark:bg-dark-900/30"
        >
          <p class="text-sm font-medium text-gray-800 dark:text-gray-200">
            {{ t("admin.settings.smtp.relays.emptyTitle") }}
          </p>
          <p class="mx-auto mt-1 max-w-xl text-xs leading-relaxed text-gray-500 dark:text-gray-400">
            {{ t("admin.settings.smtp.relays.emptyHint") }}
          </p>
        </div>

        <!-- Relay Cards -->
        <div v-else class="flex flex-col gap-4">
          <div
            v-for="(relay, idx) in relays"
            :key="relay.id"
            class="rounded-xl border border-gray-200/90 bg-white/80 p-4 shadow-xs transition-colors dark:border-dark-700/90 dark:bg-dark-900/60"
          >
            <!-- Card Header -->
            <div class="flex flex-wrap items-center justify-between gap-3 border-b border-gray-100 pb-3 dark:border-dark-800">
              <div class="flex flex-wrap items-center gap-2.5">
                <Toggle
                  :model-value="relay.enabled"
                  @update:model-value="(val: boolean) => updateRelayField(idx, 'enabled', val)"
                />
                <span class="text-sm font-semibold text-gray-900 dark:text-gray-100">
                  {{ relay.name.trim() || t("admin.settings.smtp.relays.defaultName", { index: idx + 1 }) }}
                </span>
                <UBadge :color="relayBadgeColor(relay)" variant="subtle" size="sm">
                  {{ relayBadgeLabel(relay) }}
                </UBadge>
                <span
                  v-if="statusById(relay.id)"
                  class="text-xs text-gray-500 dark:text-gray-400"
                >
                  {{
                    t("admin.settings.smtp.relays.statusMetrics", {
                      sent: statusById(relay.id)!.sent_last_hour,
                      failed: statusById(relay.id)!.failed_last_hour,
                    })
                  }}
                </span>
                <span
                  v-if="statusById(relay.id)?.cooldown_until"
                  class="text-xs font-medium text-amber-600 dark:text-amber-400"
                >
                  {{
                    t("admin.settings.smtp.relays.cooldownUntil", {
                      time: formatCooldownTime(statusById(relay.id)!.cooldown_until!),
                    })
                  }}
                </span>
              </div>

              <div class="flex items-center gap-2">
                <UButton
                  size="xs"
                  color="neutral"
                  variant="outline"
                  :loading="testingRelayId === relay.id"
                  :disabled="disabled || testingRelayId !== '' || !relay.host.trim()"
                  @click="testRelay(relay)"
                >
                  {{
                    testingRelayId === relay.id
                      ? t("admin.settings.smtp.testing")
                      : t("admin.settings.smtp.relays.testRelay")
                  }}
                </UButton>
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  :disabled="disabled"
                  @click="removeRelay(idx)"
                >
                  {{ t("admin.settings.smtp.relays.deleteRelay") }}
                </UButton>
              </div>
            </div>

            <!-- Card Fields Grid -->
            <div class="mt-4 grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.relays.name") }}
                </label>
                <UInput
                  :model-value="relay.name"
                  type="text"
                  :placeholder="t('admin.settings.smtp.relays.namePlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string) => updateRelayField(idx, 'name', val)"
                />
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.host") }}
                </label>
                <UInput
                  :model-value="relay.host"
                  type="text"
                  :placeholder="t('admin.settings.smtp.hostPlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string) => updateRelayField(idx, 'host', val)"
                />
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.port") }}
                </label>
                <UInput
                  :model-value="relay.port"
                  type="number"
                  min="1"
                  max="65535"
                  :placeholder="t('admin.settings.smtp.portPlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string | number) => updateRelayField(idx, 'port', Number(val) || 587)"
                />
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.username") }}
                </label>
                <UInput
                  :model-value="relay.username"
                  type="text"
                  :placeholder="t('admin.settings.smtp.usernamePlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string) => updateRelayField(idx, 'username', val)"
                />
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.password") }}
                </label>
                <UInput
                  :model-value="relay.password"
                  type="password"
                  autocomplete="new-password"
                  autocapitalize="off"
                  spellcheck="false"
                  :placeholder="
                    relay.password_configured && !isOriginChanged(relay)
                      ? t('admin.settings.smtp.passwordConfiguredPlaceholder')
                      : t('admin.settings.smtp.passwordPlaceholder')
                  "
                  class="w-full"
                  @update:model-value="(val: string) => onRelayPasswordInput(idx, val)"
                />
                <p
                  v-if="isOriginChanged(relay) && !relay.password"
                  class="mt-1 text-[11px] text-amber-600 dark:text-amber-400"
                >
                  {{ t("admin.settings.smtp.relays.originChangedHint") }}
                </p>
                <p
                  v-else-if="relay.password_configured"
                  class="mt-1 text-[11px] text-gray-500 dark:text-gray-400"
                >
                  {{ t("admin.settings.smtp.passwordConfiguredHint") }}
                </p>
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.fromEmail") }}
                </label>
                <UInput
                  :model-value="relay.from"
                  type="email"
                  :placeholder="t('admin.settings.smtp.fromEmailPlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string) => updateRelayField(idx, 'from', val)"
                />
                <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
                  {{ t("admin.settings.smtp.relays.fromEmailHint") }}
                </p>
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.fromName") }}
                </label>
                <UInput
                  :model-value="relay.from_name"
                  type="text"
                  :placeholder="t('admin.settings.smtp.fromNamePlaceholder')"
                  class="w-full"
                  @update:model-value="(val: string) => updateRelayField(idx, 'from_name', val)"
                />
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.relays.priority") }}
                </label>
                <UInput
                  :model-value="relay.priority"
                  type="number"
                  min="0"
                  max="1000"
                  class="w-full"
                  @update:model-value="(val: string | number) => updateRelayField(idx, 'priority', Math.max(0, Number(val) || 0))"
                />
                <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
                  {{ t("admin.settings.smtp.relays.priorityHint") }}
                </p>
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.relays.weight") }}
                </label>
                <UInput
                  :model-value="relay.weight"
                  type="number"
                  min="1"
                  max="100"
                  class="w-full"
                  @update:model-value="(val: string | number) => updateRelayField(idx, 'weight', Math.min(100, Math.max(1, Number(val) || 1)))"
                />
                <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
                  {{ t("admin.settings.smtp.relays.weightHint") }}
                </p>
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.relays.maxPerMinute") }}
                </label>
                <UInput
                  :model-value="relay.max_per_minute"
                  type="number"
                  min="0"
                  max="10000"
                  class="w-full"
                  @update:model-value="(val: string | number) => updateRelayField(idx, 'max_per_minute', Math.max(0, Number(val) || 0))"
                />
                <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
                  {{ t("admin.settings.smtp.relays.maxPerMinuteHint") }}
                </p>
              </div>

              <div>
                <label class="mb-1 block text-xs font-medium text-gray-600 dark:text-gray-300">
                  {{ t("admin.settings.smtp.relays.maxPerHour") }}
                </label>
                <UInput
                  :model-value="relay.max_per_hour"
                  type="number"
                  min="0"
                  max="100000"
                  class="w-full"
                  @update:model-value="(val: string | number) => updateRelayField(idx, 'max_per_hour', Math.max(0, Number(val) || 0))"
                />
                <p class="mt-1 text-[11px] text-gray-500 dark:text-gray-400">
                  {{ t("admin.settings.smtp.relays.maxPerHourHint") }}
                </p>
              </div>

              <div class="flex items-center justify-between rounded-xl border border-gray-200/80 px-3 py-2.5 dark:border-dark-700/80">
                <div>
                  <span class="block text-xs font-medium text-gray-700 dark:text-gray-200">
                    {{ t("admin.settings.smtp.useTls") }}
                  </span>
                  <span class="block text-[11px] text-gray-500 dark:text-gray-400">
                    {{ t("admin.settings.smtp.useTlsHint") }}
                  </span>
                </div>
                <Toggle
                  :model-value="relay.use_tls"
                  @update:model-value="(val: boolean) => updateRelayField(idx, 'use_tls', val)"
                />
              </div>
            </div>
          </div>
        </div>
      </SettingGroup>
    </SettingPanel>
  </SettingsSection>
</template>

<script setup lang="ts">
import { computed, ref } from "vue";
import { useI18n } from "vue-i18n";
import { adminAPI } from "@/api";
import type {
  SmtpDispatchStrategy,
  SmtpRelayStatus,
} from "@/api/admin/settings";
import { useAppStore } from "@/stores";
import { extractApiErrorMessage } from "@/utils/apiError";
import Select from "@/components/common/Select.vue";
import Toggle from "@/components/common/Toggle.vue";
import SettingPanel from "@/components/common/SettingPanel.vue";
import SettingGroup from "@/components/common/SettingGroup.vue";
import SettingRow from "@/components/common/SettingRow.vue";
import SettingsSection from "@/views/admin/settings/SettingsSection.vue";

export interface SmtpRelayFormItem {
  id: string;
  name: string;
  enabled: boolean;
  priority: number;
  weight: number;
  host: string;
  port: number;
  username: string;
  password: string;
  password_configured: boolean;
  password_dirty: boolean;
  saved_host: string;
  saved_port: number;
  from: string;
  from_name: string;
  use_tls: boolean;
  max_per_minute: number;
  max_per_hour: number;
}

const props = defineProps<{
  strategy: SmtpDispatchStrategy;
  relays: SmtpRelayFormItem[];
  statuses: SmtpRelayStatus[];
  disabled?: boolean;
}>();

const emit = defineEmits<{
  (e: "update:strategy", value: SmtpDispatchStrategy): void;
  (e: "update:relays", value: SmtpRelayFormItem[]): void;
}>();

const { t } = useI18n();
const appStore = useAppStore();
const testingRelayId = ref("");

const strategyOptions = computed(() => [
  {
    value: "failover",
    label: t("admin.settings.smtp.relays.strategyFailover"),
  },
  {
    value: "weighted_round_robin",
    label: t("admin.settings.smtp.relays.strategyWeightedRoundRobin"),
  },
]);

const statusMap = computed(() => {
  const m = new Map<string, SmtpRelayStatus>();
  for (const s of props.statuses || []) {
    m.set(s.id.toLowerCase(), s);
  }
  return m;
});

const primaryStatus = computed(() => statusMap.value.get("primary") || null);

function statusById(id: string): SmtpRelayStatus | undefined {
  return statusMap.value.get(id.toLowerCase());
}

function onStrategyChange(value: string | number | boolean | null) {
  const normalized: SmtpDispatchStrategy =
    value === "weighted_round_robin" ? "weighted_round_robin" : "failover";
  emit("update:strategy", normalized);
}

function generateRelayId(): string {
  const rand = Math.random().toString(16).slice(2, 10);
  return `relay-${Date.now().toString(36)}-${rand}`;
}

function addRelay() {
  if (props.relays.length >= 20) return;
  const nextIndex = props.relays.length + 1;
  const next: SmtpRelayFormItem = {
    id: generateRelayId(),
    name: t("admin.settings.smtp.relays.defaultName", { index: nextIndex }),
    enabled: true,
    priority: 10,
    weight: 1,
    host: "",
    port: 587,
    username: "",
    password: "",
    password_configured: false,
    password_dirty: false,
    saved_host: "",
    saved_port: 587,
    from: "",
    from_name: "",
    use_tls: true,
    max_per_minute: 30,
    max_per_hour: 300,
  };
  emit("update:relays", [...props.relays, next]);
}

function removeRelay(idx: number) {
  const next = props.relays.filter((_, i) => i !== idx);
  emit("update:relays", next);
}

function updateRelayField<K extends keyof SmtpRelayFormItem>(
  idx: number,
  key: K,
  value: SmtpRelayFormItem[K],
) {
  const next = props.relays.map((item, i) =>
    i === idx ? { ...item, [key]: value } : item,
  );
  emit("update:relays", next);
}

function onRelayPasswordInput(idx: number, value: string) {
  const next = props.relays.map((item, i) =>
    i === idx ? { ...item, password: value, password_dirty: true } : item,
  );
  emit("update:relays", next);
}

function isOriginChanged(relay: SmtpRelayFormItem): boolean {
  if (!relay.password_configured || !relay.saved_host) return false;
  return (
    relay.host.trim().toLowerCase() !== relay.saved_host.trim().toLowerCase() ||
    (relay.port || 587) !== (relay.saved_port || 587)
  );
}

function statusBadgeColor(status: SmtpRelayStatus): "success" | "warning" | "neutral" {
  if (!status.enabled) return "neutral";
  if (status.healthy) return "success";
  return "warning";
}

function statusBadgeLabel(status: SmtpRelayStatus): string {
  if (!status.enabled) return t("admin.settings.smtp.relays.statusDisabled");
  if (status.healthy) return t("admin.settings.smtp.relays.statusHealthy");
  return t("admin.settings.smtp.relays.statusCooldown");
}

function relayBadgeColor(relay: SmtpRelayFormItem): "success" | "warning" | "neutral" {
  if (!relay.enabled) return "neutral";
  const st = statusById(relay.id);
  if (!st) return "success";
  return statusBadgeColor(st);
}

function relayBadgeLabel(relay: SmtpRelayFormItem): string {
  if (!relay.enabled) return t("admin.settings.smtp.relays.statusDisabled");
  const st = statusById(relay.id);
  if (!st) return t("admin.settings.smtp.relays.statusHealthy");
  return statusBadgeLabel(st);
}

function formatCooldownTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

async function testRelay(relay: SmtpRelayFormItem) {
  testingRelayId.value = relay.id;
  try {
    const result = await adminAPI.settings.testSmtpConnection({
      relay_id: relay.id,
      smtp_host: relay.host,
      smtp_port: relay.port || 587,
      smtp_username: relay.username,
      smtp_password: relay.password_dirty ? relay.password : "",
      smtp_use_tls: relay.use_tls,
    });
    appStore.showSuccess(
      result.message || t("admin.settings.smtpConnectionSuccess"),
    );
  } catch (error: unknown) {
    appStore.showError(
      extractApiErrorMessage(error, t("admin.settings.failedToTestSmtp")),
    );
  } finally {
    testingRelayId.value = "";
  }
}
</script>
