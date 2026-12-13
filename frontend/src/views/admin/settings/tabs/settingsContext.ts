import { inject, type InjectionKey } from "vue";
import type { SettingsViewState } from "../useSettingsViewState";

export const SETTINGS_VIEW_CONTEXT_KEY: InjectionKey<SettingsViewState> = Symbol(
  "admin-settings-view-context",
);

export function useSettingsContext(): SettingsViewState {
  const context = inject(SETTINGS_VIEW_CONTEXT_KEY);
  if (!context) {
    throw new Error("useSettingsContext must be used inside SettingsView");
  }
  return context;
}
