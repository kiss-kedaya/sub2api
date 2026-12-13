// Examples follow the site being viewed, including an HTTP IP address and port.
// Never infer HTTPS, borrow a production host, or interpolate stored API keys.
export function resolveDocsOrigin(value: string): string {
  try {
    const url = new URL(value)
    if ((url.protocol === 'https:' || url.protocol === 'http:') && !url.username && !url.password) return url.origin
  } catch { /* The browser always supplies a valid origin; tests may not. */ }
  return 'http://localhost'
}
