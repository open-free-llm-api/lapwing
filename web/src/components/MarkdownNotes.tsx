import type { ReactNode } from 'react'

// Minimal, safe Markdown renderer for first-party release notes.
// Builds React elements only (never innerHTML), so note text is escaped by
// construction. Supports the subset our release bodies use: ##/### headings,
// paragraphs, - and 1. lists, tables, **bold**, `code`, and [text](https) links.

function renderInline(text: string, keyPrefix: string): ReactNode[] {
  const nodes: ReactNode[] = []
  const pattern = /(\*\*[^*]+\*\*|`[^`]+`|\[[^\]]+\]\(https?:\/\/[^)\s]+\))/g
  let last = 0
  let i = 0
  for (const match of text.matchAll(pattern)) {
    const idx = match.index ?? 0
    if (idx > last) nodes.push(text.slice(last, idx))
    const token = match[0]
    const key = `${keyPrefix}-${i++}`
    if (token.startsWith('**')) {
      nodes.push(<strong key={key} className="font-semibold text-label-slate-800">{token.slice(2, -2)}</strong>)
    } else if (token.startsWith('`')) {
      nodes.push(<code key={key} className="rounded bg-slate-100 px-1 py-px font-mono text-[10px] text-label-slate-700">{token.slice(1, -1)}</code>)
    } else {
      const m = /^\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)$/.exec(token)
      if (m) {
        const codeLabel = /^`([^`]+)`$/.exec(m[1])
        nodes.push(
          <a key={key} href={m[2]} target="_blank" rel="noreferrer" className="font-medium text-label-violet-700 hover:underline">
            {codeLabel ? <code className="rounded bg-violet-100/80 px-1 py-px font-mono text-[10px]">{codeLabel[1]}</code> : m[1]}
          </a>,
        )
      } else {
        nodes.push(token)
      }
    }
    last = idx + token.length
  }
  if (last < text.length) nodes.push(text.slice(last))
  return nodes
}

function splitTableRow(line: string): string[] {
  return line.trim().replace(/^\||\|$/g, '').split('|').map((cell) => cell.trim())
}

function isTableSeparator(line: string): boolean {
  return /^\|?[\s:|-]+\|?$/.test(line.trim()) && line.includes('-')
}

export function MarkdownNotes({ source }: { source: string }) {
  const lines = source.replace(/\r\n/g, '\n').split('\n')
  const blocks: ReactNode[] = []
  let i = 0
  let blockIdx = 0
  const key = () => `md-${blockIdx++}`

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed) {
      i++
      continue
    }
    const heading = /^(#{2,4})\s+(.*)$/.exec(trimmed)
    if (heading) {
      blocks.push(
        <p key={key()} className="mt-2 font-semibold text-label-slate-800 first:mt-0">
          {renderInline(heading[2], key())}
        </p>,
      )
      i++
      continue
    }
    // Table: header row followed by a separator row.
    if (trimmed.startsWith('|') && i + 1 < lines.length && isTableSeparator(lines[i + 1])) {
      const header = splitTableRow(trimmed)
      i += 2
      const rows: string[][] = []
      while (i < lines.length && lines[i].trim().startsWith('|')) {
        rows.push(splitTableRow(lines[i]))
        i++
      }
      blocks.push(
        <div key={key()} className="my-2 overflow-x-auto">
          <table className="w-full border-collapse text-left">
            <thead>
              <tr>
                {header.map((cell, ci) => (
                  <th key={ci} className="border border-slate-200 bg-slate-50 px-2 py-1 font-semibold text-label-slate-700">
                    {renderInline(cell, `${key()}-h${ci}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((row, ri) => (
                <tr key={ri}>
                  {header.map((_, ci) => (
                    <td key={ci} className="border border-slate-200 px-2 py-1 align-top">
                      {renderInline(row[ci] ?? '', `${key()}-r${ri}c${ci}`)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        </div>,
      )
      continue
    }
    if (/^[-*]\s+/.test(trimmed) || /^\d+\.\s+/.test(trimmed)) {
      const ordered = /^\d+\.\s+/.test(trimmed)
      const items: string[] = []
      while (i < lines.length) {
        const t = lines[i].trim()
        if (ordered ? /^\d+\.\s+/.test(t) : /^[-*]\s+/.test(t)) {
          items.push(t.replace(ordered ? /^\d+\.\s+/ : /^[-*]\s+/, ''))
          i++
        } else {
          break
        }
      }
      const ListTag = ordered ? 'ol' : 'ul'
      blocks.push(
        <ListTag key={key()} className={`my-1 space-y-0.5 pl-4 ${ordered ? 'list-decimal' : 'list-disc'}`}>
          {items.map((item, ii) => (
            <li key={ii}>{renderInline(item, `${key()}-li${ii}`)}</li>
          ))}
        </ListTag>,
      )
      continue
    }
    // Paragraph: consecutive plain lines joined with spaces.
    const para: string[] = [trimmed]
    i++
    while (i < lines.length) {
      const t = lines[i].trim()
      if (!t || /^(#{2,4})\s+/.test(t) || /^[-*]\s+/.test(t) || /^\d+\.\s+/.test(t) || t.startsWith('|')) break
      para.push(t)
      i++
    }
    blocks.push(<p key={key()}>{renderInline(para.join(' '), key())}</p>)
  }

  return <div className="space-y-1.5 text-[11px] leading-relaxed text-label-slate-600">{blocks}</div>
}
