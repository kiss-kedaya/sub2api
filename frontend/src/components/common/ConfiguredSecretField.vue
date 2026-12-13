<template>
  <UFormField :class="fieldClass">
    <template #label>
      <div class="flex items-center gap-2">
        <span>{{ label }}</span>
        <UBadge
          :color="configured ? 'success' : 'neutral'"
          variant="subtle"
          size="xs"
          :data-testid="badgeTestId || undefined"
        >
          {{ configured ? configuredText : notConfiguredText }}
        </UBadge>
      </div>
    </template>
    <UInput
      v-model="model"
      type="password"
      autocomplete="new-password"
      :autocapitalize="autocapitalize"
      :spellcheck="spellcheck"
      class="w-full"
      :disabled="disabled"
      :placeholder="configured ? configuredPlaceholder : emptyPlaceholder"
      :data-testid="inputTestId || undefined"
    />
  </UFormField>
</template>

<script setup lang="ts">
const model = defineModel<string>({ default: '' })

withDefaults(
  defineProps<{
    label: string
    configured: boolean
    configuredText: string
    notConfiguredText: string
    configuredPlaceholder: string
    emptyPlaceholder: string
    disabled?: boolean
    fieldClass?: string
    badgeTestId?: string
    inputTestId?: string
    autocapitalize?: string
    spellcheck?: boolean
  }>(),
  {
    disabled: false,
    fieldClass: '',
    badgeTestId: '',
    inputTestId: '',
    autocapitalize: undefined,
    spellcheck: undefined,
  },
)
</script>
