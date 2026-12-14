<template>
  <div
    class="markdown-body prose prose-sm max-w-none dark:prose-invert"
    v-html="sanitizedHtml"
  ></div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { marked } from 'marked'
import { sanitizeMarkdownHtml } from '@/utils/sanitize'
import '@/styles/announcement-markdown.css'

const props = defineProps<{
  content: string
  forbidExternalImages?: boolean
}>()

const sanitizedHtml = computed(() => {
  if (!props.content) return ''
  const html = marked.parse(props.content, {
    breaks: true,
    gfm: true,
    async: false,
  }) as string
  return sanitizeMarkdownHtml(html, {
    forbidExternalImages: props.forbidExternalImages === true,
  })
})
</script>
