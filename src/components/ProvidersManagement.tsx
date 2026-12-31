import { useCallback, useEffect, useState } from 'react';
import { request, type CoreError } from '../lib/core-bridge';
import { ProviderCard } from './ProviderCard';
import type { ProviderConfig, ProviderPresetView } from '../types';

export interface ProvidersManagementProps {
  coreOnline: boolean;
  /** Called after a provider is added or removed so sibling routing UIs can refresh. */
  onChanged?: () => void;
}

/**
 * ProvidersManagement shows all provider presets grouped by tier (Priority,
 * Paid, Custom), with configured providers shown as editable cards and
 * unconfigured providers as "Add" cards.
 */
export function ProvidersManagement({ coreOnline, onChanged }: ProvidersManagementProps) {
  const [presets, setPresets] = useState<ProviderPresetView[]>([]);
  const [configs, setConfigs] = useState<ProviderConfig[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [saveError, setSaveError] = useState<string | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    setError(null);
    try {
      const [presetsRes, configsRes] = await Promise.all([
        request<{ presets: ProviderPresetView[] }>('providers.presets', undefined, { timeoutMs: 10_000 }),
        request<{ configs: ProviderConfig[] }>('providers.list', undefined, { timeoutMs: 10_000 }),
      ]);
      setPresets(presetsRes.presets ?? []);
      setConfigs(configsRes.configs ?? []);
    } catch (err) {
      const ce = err as CoreError;
      setError(ce?.message ?? 'Failed to load providers');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const refreshConfigs = useCallback(async () => {
    try {
      const configsRes = await request<{ configs: ProviderConfig[] }>('providers.list', undefined, {
        timeoutMs: 10_000,
      });
      setConfigs(configsRes.configs ?? []);
    } catch {
      // Keep the current list if the refresh fails.
    }
  }, []);

  const handleConfigure = useCallback(() => {
    // A provider was created in a ProviderCard; reload configs so the card
    // switches to the configured state without reloading the whole panel.
    void refreshConfigs().then(() => onChanged?.());
  }, [refreshConfigs, onChanged]);

  const handleReconfigure = useCallback((config: ProviderConfig) => {
    setConfigs((prev) => prev.map((c) => (c.id === config.id ? config : c)));
    onChanged?.();
  }, [onChanged]);

  const handleRemove = useCallback(async (id: string) => {
    setSaveError(null);
    try {
      await request('providers.delete', { id }, { timeoutMs: 10_000 } as any);
      setConfigs((prev) => prev.filter((c) => c.id !== id));
      onChanged?.();
    } catch (err) {
      const ce = err as CoreError;
      setSaveError(ce?.message ?? 'Remove failed');
    }
  }, [onChanged]);

  if (loading) {
    return (
      <div className="providers-management">
        <div className="providers-loading">Loading providers…</div>
      </div>
    );
  }

  if (error) {
    return (
      <div className="providers-management">
        <div className="providers-error">{error}</div>
      </div>
    );
  }

  const byTier: Record<string, ProviderPresetView[]> = { priority: [], paid: [], custom: [] };
  for (const p of presets) {
    if (byTier[p.tier]) {
      byTier[p.tier].push(p);
    } else {
      byTier[p.tier] = [p];
    }
  }

  const configById = new Map(configs.map((c) => [c.providerId, c]));

  const tierLabels: Record<string, string> = {
    priority: 'Priority providers',
    paid: 'Paid providers',
    custom: 'Custom OpenAI-compatible',
  };

  return (
    <div className="providers-management">
      {saveError && (
        <div className="providers-error" role="alert">
          {saveError}
        </div>
      )}
      <div className="providers-tiers">
        {(['priority', 'paid', 'custom'] as const).map((tier) => {
          const tierPresets = byTier[tier];
          if (!tierPresets || tierPresets.length === 0) return null;
          return (
            <div key={tier} className="providers-tier">
              <h3 className="providers-tier-title">{tierLabels[tier]}</h3>
              <div className="providers-tier-grid">
                {tierPresets.map((preset) => {
                  const config = configById.get(preset.id) ?? null;
                  return (
                    <ProviderCard
                      key={preset.id}
                      preset={preset}
                      config={config}
                      onConfigure={handleConfigure}
                      onReconfigure={handleReconfigure}
                      onRemove={handleRemove}
                    />
                  );
                })}
              </div>
            </div>
          );
        })}
      </div>
      {!coreOnline && (
        <div className="providers-offline">
          Go core is offline. Provider management requires the core to be running.
        </div>
      )}
    </div>
  );
}

export default ProvidersManagement;
