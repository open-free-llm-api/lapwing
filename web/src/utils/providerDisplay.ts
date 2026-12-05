export function formatProviderLabel(p: {
  name: string
  label?: string
  source?: string
}): string {
  const name = (p.name || '').trim()
  const label = (p.label || '').trim()
  if (!label) return name
  if (p.source === 'freellm_curated') return label
  if (name.toLowerCase().includes(label.toLowerCase())) return name
  return `${name} · ${label}`
}
