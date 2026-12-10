import { Check, ChevronRight, Cloud, Import as ImportIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import type { AgentInfo, GatewayConfig, StatsData } from '../api'

interface Props {
  config: GatewayConfig
  agents: AgentInfo[]
  activity: NonNullable<StatsData['setup_activity']>
  paused: boolean
  onNavigate: (tab: string, extra?: Record<string, string>) => void
  onOpenCloudImport?: (mode: 'vault' | 'catalog') => void
  onResume: () => void
  onSkip: () => void
}

export function OverviewSetup({ config, agents, activity, paused, onNavigate, onOpenCloudImport, onResume, onSkip }: Props) {
  const { t } = useTranslation()
  const providers = config.providers || []
  const active = providers.filter(p => config.active_providers == null || config.active_providers.includes(p.name))
  const isKeylessCurated = (p: (typeof active)[number]) => p.source === 'freellm_curated' && !p.api_key?.trim()
  const testable = active.filter(p => !isKeylessCurated(p))
  const verifiedProvider =
    testable.find(p => p.models?.some(model => p.model_status?.[model]?.available)) ||
    active.find(p => p.models?.some(model => p.model_status?.[model]?.available))
  const verified = Boolean(verifiedProvider)
  const provider =
    verifiedProvider ||
    testable.find(p => p.models?.some(model => p.model_status?.[model]?.available !== false)) ||
    testable[0] ||
    active.find(p => p.models?.some(model => p.model_status?.[model]?.available !== false)) ||
    active[0]
  const proxyAgents = agents.filter(a => a.supports_proxy !== false && a.integration_mode !== 'config_only')
  const connected = proxyAgents.find(a => a.active_mode === 'gateway' || a.active_mode === 'direct_provider' || (!a.active_mode && a.status === 'configured'))
  const installed = proxyAgents.find(a => a.cli_installed)
  // Order: add -> verify -> playground. The gateway is live once the
  // Playground answers; connecting an agent comes after, as a follow-up
  // nudge, not a blocking step. Keyless catalog imports stay inactive until
  // keyed, so when no active testable provider exists yet, step 2 becomes
  // "fill in the key" for the first keyless curated import.
  const steps = ['channel', 'model', 'request', 'agent']
  const keylessCurated = providers.find(isKeylessCurated)
  const doneRequest = activity.playground_succeeded || activity.client_succeeded
  // The key step only blocks when nothing can be verified yet: as soon as
  // one active provider is testable, verification proceeds with it and the
  // remaining keyless imports can be keyed later from the Providers page.
  const hasTestable = testable.length > 0
  const needsKey = !verified && !activity.playground_succeeded && !!keylessCurated && !hasTestable
  let current = 0
  if (provider || needsKey) {
    current = 1
    if (verified || activity.playground_succeeded) current = doneRequest ? 3 : 2
  }
  let action = steps[current]
  if (current === 1) action = needsKey ? 'key' : 'models'
  if (paused) action = 'resume'
  const agent = connected?.name || installed?.name
  const act = () => {
    if (paused) return onResume()
    if (current === 0) return onNavigate('providers', { action: 'add' })
    if (current === 1 && needsKey && keylessCurated)
      return onNavigate('providers', { selectedId: keylessCurated.name, action: 'edit' })
    if (provider && action === 'models') return onNavigate('providers', { selectedId: provider.name })
    if (current === 2 && provider) {
      const model =
        provider.models?.find((m) => provider.model_status?.[m]?.available) || provider.models?.[0] || ''
      return onNavigate('playground', { provider: provider.name, model })
    }
    onNavigate('agents')
  }

  return (
    <section className="rounded-2xl border border-slate-200 bg-panel p-5 shadow-xs sm:p-7" aria-labelledby="setup-title">
      <div className="flex flex-wrap items-baseline justify-between gap-3">
        <h3 id="setup-title" className="text-lg font-bold text-label-slate-900">{t('setup.title')}</h3>
        {current > 0 && <button type="button" onClick={onSkip} className="cursor-pointer text-xs font-medium text-label-slate-600 hover:text-label-violet-700">{t('setup.dashboard')}</button>}
      </div>
      <ol className="my-6 grid grid-cols-2 gap-3 lg:grid-cols-4">
        {steps.map((id, i) => (
          <li key={id} aria-current={i === current ? 'step' : undefined} className="flex items-center gap-2 text-sm">
            <span className={`grid h-7 w-7 shrink-0 place-items-center rounded-full text-xs font-semibold ${i === current ? 'bg-violet-600 text-white' : i < current ? 'bg-emerald-50 text-label-emerald-700' : 'bg-slate-100 text-label-slate-500'}`}>
              {i < current ? <Check size={15} /> : i + 1}
            </span>
            <span className={i === current ? 'font-semibold text-label-slate-900' : 'text-label-slate-600'}>{t(`setup.step_${id}`)}</span>
          </li>
        ))}
      </ol>
      <div className="rounded-xl bg-violet-50/60 p-4 sm:p-5">
        <p className="mb-4 text-sm leading-6 text-label-slate-700">
          {t(`setup.hint_${action}${action === 'agent' && agent ? '_detected' : ''}`, { agent, provider: action === 'key' ? (keylessCurated?.label || keylessCurated?.name) : (provider?.label || provider?.name) })}
        </p>
        <div className="flex flex-wrap items-center gap-3">
          <button type="button" onClick={act} className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-violet-600 px-4 py-2 text-sm font-semibold text-white hover:bg-violet-700">
            {t(`setup.action_${action}`)} <ChevronRight size={15} />
          </button>
          {!paused && current === 0 && (
            <button
              type="button"
              onClick={() => onNavigate('settings', { section: 'storage' })}
              className="inline-flex cursor-pointer items-center gap-1.5 text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors"
            >
              <ImportIcon className="w-3.5 h-3.5 shrink-0" />
              <span>{t('setup.action_backup_import')}</span>
            </button>
          )}
          {!paused && current === 0 && onOpenCloudImport && (

            <button
              type="button"
              onClick={() => onOpenCloudImport('catalog')}
              className="inline-flex cursor-pointer items-center gap-1.5 text-xs font-medium text-label-slate-500 hover:text-label-violet-700 transition-colors"
            >
              <Cloud className="w-3.5 h-3.5 shrink-0" />
              <span>{t('setup.action_cloud_import')}</span>
            </button>
          )}
        </div>
      </div>
    </section>
  )
}

// After the gateway is live, invite the user — once, by name — to hand
// their detected local agent over to it. No agent installed, no card.
export function SetupAgentNudge({ agents, onNavigate, onDismiss }: {
  agents: AgentInfo[]
  onNavigate: (tab: string, extra?: Record<string, string>) => void
  onDismiss: () => void
}) {
  const { t } = useTranslation()
  const proxyAgents = agents.filter(a => a.supports_proxy !== false && a.integration_mode !== 'config_only')
  const connected = proxyAgents.some(a => a.active_mode === 'gateway' || a.active_mode === 'direct_provider' || (!a.active_mode && a.status === 'configured'))
  const installed = proxyAgents.find(a => a.cli_installed)
  if (connected || !installed) return null
  return (
    <section className="rounded-2xl border border-emerald-200 bg-emerald-50/60 p-5 shadow-xs sm:p-6" aria-labelledby="agent-nudge-title">
      <h3 id="agent-nudge-title" className="text-base font-bold text-label-slate-900">{t('setup.nudge_title')}</h3>
      <p className="mt-2 text-sm leading-6 text-label-slate-700">{t('setup.nudge_body', { agent: installed.name })}</p>
      <div className="mt-4 flex flex-wrap items-center gap-3">
        <button
          type="button"
          onClick={() => onNavigate('agents')}
          className="inline-flex cursor-pointer items-center gap-2 rounded-lg bg-violet-600 px-4 py-2 text-sm font-semibold text-white hover:bg-violet-700"
        >
          {t('setup.nudge_action', { agent: installed.name })} <ChevronRight size={15} />
        </button>
        <button
          type="button"
          onClick={onDismiss}
          className="cursor-pointer text-xs font-medium text-label-slate-500 hover:text-label-slate-700"
        >
          {t('setup.nudge_dismiss')}
        </button>
      </div>
    </section>
  )
}
