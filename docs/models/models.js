(() => {
  'use strict';

  const DATA_URL = '../intel/v1/models.json';
  const MAX_SAFE_TOKENS = 100_000_000_000_000;
  const VOLUME_SLIDERS = {
    calls: { sliderId: 'callsSlider', steps: [0, 1000, 2000, 5000, 10000, 15000, 20000, 30000, 40000, 50000, 75000, 100000, 150000, 200000, 300000, 500000, 750000, 1000000, 1500000, 2000000, 3000000, 5000000, 10000000] },
    avgIn: { sliderId: 'avgInSlider', steps: [0, 250, 500, 1000, 1500, 2000, 3000, 4000, 6000, 8000, 10000, 12000, 16000, 20000, 32000, 50000, 64000, 100000, 128000, 200000] },
    avgOut: { sliderId: 'avgOutSlider', steps: [0, 50, 100, 150, 200, 300, 400, 500, 600, 800, 1000, 1500, 2000, 3000, 4000, 6000, 8000, 12000, 16000] },
  };
  const presets = {
    coding: { models: ['claude-opus-4-5', 'claude-opus-4-6', 'claude-opus-5-6'], calls: 50000, avgIn: 4000, avgOut: 800, cache: 50, reasoningPct: 85, reasoningEffort: 'high' },
    support: { models: ['claude-sonnet-4-6', 'gpt-5.4', 'claude-sonnet-5'], calls: 100000, avgIn: 4000, avgOut: 250, cache: 0, reasoningPct: 0, reasoningEffort: '' },
    rag: { models: ['gpt-4o-2024-08-06', 'gpt-4o', 'claude-opus-4-6'], calls: 50000, avgIn: 12000, avgOut: 800, cache: 50, reasoningPct: 0, reasoningEffort: '' },
  };
  const providerNames = {
    anthropic: 'Anthropic', azure: 'Microsoft Foundry', bedrock: 'Amazon Bedrock',
    deepinfra: 'DeepInfra', deepseek: 'DeepSeek', fireworks: 'Fireworks', google: 'Google',
    groq: 'Groq', mistral: 'Mistral', moonshotai: 'Moonshot AI', openai: 'OpenAI',
    openrouter: 'OpenRouter', together: 'Together AI', vertex: 'Google Vertex AI', xai: 'xAI',
  };
  const elements = {};
  let pack = null;
  let modelEntries = [];
  let wasmReady = false;
  let wasmPromise = null;

  function byId(id) {
    const element = document.getElementById(id);
    if (!element) throw new Error(`Missing calculator element: ${id}`);
    return element;
  }

  function initElements() {
    [
      'packMeta', 'loadError', 'retryLoad', 'calculatorForm', 'providerFilter', 'modelSelect',
      'modelPriceHint', 'calls', 'callsSlider', 'avgIn', 'avgInSlider', 'avgOut', 'avgOutSlider', 'cachePct', 'cacheValue',
      'reasoningControls', 'reasoningPct', 'reasoningValue', 'reasoningEffortWrap', 'reasoningEffort',
      'totalIn', 'totalOut', 'copyShare', 'copyStatus', 'currencyBadge', 'baselineCost', 'annualCost',
      'uncachedCost', 'cachedCost', 'outputCost', 'reasoningCostRow', 'reasoningCost',
      'modelCapabilities', 'modelDetailsPanel', 'modelDetailsTitle', 'modelDetailsSubtitle',
      'modelStatusBadge', 'modelDetailsBody', 'tierOne', 'tierTwo',
      'engineShareBtn', 'ctaShareBtn',
    ].forEach((id) => { elements[id] = byId(id); });
  }

  function text(element, value) {
    element.textContent = value;
  }

  function money(value) {
    const safeValue = Number.isFinite(value) ? Math.max(0, value) : 0;
    return new Intl.NumberFormat('en-US', { style: 'currency', currency: pack?.currency || 'USD', maximumFractionDigits: safeValue < 1 ? 4 : 2 }).format(safeValue);
  }

  function formatCompact(value) {
    if (!Number.isFinite(value) || value < 0) return '0';
    return new Intl.NumberFormat('en-US', { notation: 'compact', maximumFractionDigits: 2 }).format(value);
  }

  function safeNumber(element) {
    const raw = element.value.trim();
    if (raw === '') return 0;
    const value = Number(raw);
    if (!Number.isFinite(value) || value < 0) return 0;
    return Math.min(Math.floor(value), MAX_SAFE_TOKENS);
  }

  function hasPrices(spec) {
    return spec && Number.isFinite(spec.input_per_1m) && spec.input_per_1m >= 0 &&
      Number.isFinite(spec.output_per_1m) && spec.output_per_1m >= 0;
  }

  function addOption(select, value, label) {
    const option = document.createElement('option');
    option.value = value;
    option.textContent = label;
    select.append(option);
  }

  function populateProviderFilters() {
    const selectedProvider = elements.providerFilter.value;
    elements.providerFilter.replaceChildren();
    addOption(elements.providerFilter, 'all', 'All providers');
    const providers = [...new Set(modelEntries.map(([, spec]) => spec.provider))].sort();
    for (const provider of providers) {
      const label = providerNames[provider] || provider;
      addOption(elements.providerFilter, provider, label);
    }
    elements.providerFilter.value = providers.includes(selectedProvider) ? selectedProvider : 'all';
  }

  function filteredModels(provider) {
    return modelEntries.filter(([, spec]) => provider === 'all' || spec.provider === provider);
  }

  function populateModelSelect(preferredModel) {
    const current = preferredModel || elements.modelSelect.value;
    const results = filteredModels(elements.providerFilter.value);
    elements.modelSelect.replaceChildren();
    for (const [model, spec] of results) {
      addOption(elements.modelSelect, model, `${model} · ${providerNames[spec.provider] || spec.provider}`);
    }
    elements.modelSelect.disabled = results.length === 0;
    if (!results.length) {
      addOption(elements.modelSelect, '', 'No matching priced models');
      return;
    }
    elements.modelSelect.value = results.some(([model]) => model === current) ? current : results[0][0];
    updateCalculator();
  }

  function syncReasoningControls(spec, preferredEffort) {
    const supportsReasoning = spec?.supports_reasoning === true;
    elements.reasoningControls.hidden = !supportsReasoning;
    if (!supportsReasoning) {
      elements.reasoningEffortWrap.hidden = true;
      elements.reasoningEffort.value = '';
      return;
    }
    const levels = Array.isArray(spec.reasoning_effort_levels) ? spec.reasoning_effort_levels : [];
    const current = preferredEffort !== undefined ? preferredEffort : elements.reasoningEffort.value;
    elements.reasoningEffort.replaceChildren();
    addOption(elements.reasoningEffort, '', 'Not specified');
    if (levels.length >= 2) {
      for (const level of levels) addOption(elements.reasoningEffort, level, level);
      elements.reasoningEffort.value = levels.includes(current) ? current : '';
      elements.reasoningEffortWrap.hidden = false;
    } else {
      elements.reasoningEffort.value = '';
      elements.reasoningEffortWrap.hidden = true;
    }
  }

  function getInputs() {
    const spec = currentSpec();
    const calls = safeNumber(elements.calls);
    const averageInput = safeNumber(elements.avgIn);
    const averageOutput = safeNumber(elements.avgOut);
    const supportsReasoning = spec?.supports_reasoning === true;
    return {
      calls,
      averageInput,
      averageOutput,
      totalIn: calls * averageInput,
      totalOut: calls * averageOutput,
      cachePct: Math.min(90, Math.max(0, safeNumber(elements.cachePct))),
      reasoningPct: supportsReasoning ? Math.min(95, Math.max(0, safeNumber(elements.reasoningPct))) : 0,
      reasoningEffort: supportsReasoning ? (elements.reasoningEffort.value || '').trim() : '',
    };
  }

  function currentSpec() {
    return pack?.models?.[elements.modelSelect.value] || null;
  }

  function providerLabel(provider) {
    return providerNames[provider] || provider;
  }

  function createBadge(label, extraClass = '') {
    const badge = document.createElement('span');
    badge.className = `capability-badge${extraClass ? ` ${extraClass}` : ''}`;
    badge.textContent = label;
    return badge;
  }

  function titleCase(value) {
    if (!value) return '';
    return value.charAt(0).toUpperCase() + value.slice(1);
  }

  function renderCapabilities(spec, averageInput = 0) {
    const alerts = [];
    if (Number.isFinite(spec.long_context_threshold_tokens) && spec.long_context_threshold_tokens > 0 &&
      Number.isFinite(averageInput) && averageInput > spec.long_context_threshold_tokens) {
      alerts.push(`Long-context tier active (> ${formatCompact(spec.long_context_threshold_tokens)})`);
    }
    if (spec.status === 'deprecated') {
      alerts.push(spec.deprecated_date ? `Deprecated: ${spec.deprecated_date}` : 'Deprecated');
    }
    elements.modelCapabilities.replaceChildren(
      ...alerts.map((label) => createBadge(label, 'badge-warning')),
    );
    elements.modelCapabilities.hidden = alerts.length === 0;
  }

  function selectModelFromDetails(targetModel) {
    if (!pack?.models?.[targetModel] || !hasPrices(pack.models[targetModel])) return;
    document.querySelectorAll('[data-preset]').forEach((button) => {
      button.setAttribute('aria-pressed', 'false');
    });
    const inCurrentFilter = filteredModels(elements.providerFilter.value).some(([id]) => id === targetModel);
    if (!inCurrentFilter) elements.providerFilter.value = 'all';
    populateModelSelect(targetModel);
  }

  function makeSpecSection(title) {
    const section = document.createElement('section');
    section.className = 'spec-section';
    const heading = document.createElement('h3');
    heading.className = 'spec-section-title';
    heading.textContent = title;
    section.append(heading);
    return section;
  }

  function makeRateTile(label, value) {
    const tile = document.createElement('div');
    tile.className = 'spec-rate-tile';
    const labelEl = document.createElement('span');
    labelEl.className = 'spec-rate-label';
    labelEl.textContent = label;
    const valueEl = document.createElement('strong');
    valueEl.className = 'spec-rate-value';
    valueEl.textContent = value;
    tile.append(labelEl, valueEl);
    return tile;
  }

  function makeSpecRow(label, value, extraClass = '') {
    const row = document.createElement('div');
    row.className = 'spec-row';
    const dt = document.createElement('dt');
    dt.textContent = label;
    const dd = document.createElement('dd');
    if (extraClass) dd.className = extraClass;
    dd.textContent = value;
    row.append(dt, dd);
    return row;
  }

  function makeChipRow(label, items) {
    const row = document.createElement('div');
    row.className = 'spec-row-stacked';
    const dt = document.createElement('dt');
    dt.textContent = label;
    const dd = document.createElement('dd');
    const chipWrap = document.createElement('div');
    chipWrap.className = 'spec-chip-row';
    for (const item of items) {
      const chip = document.createElement('span');
      chip.className = 'spec-chip';
      chip.textContent = item;
      chipWrap.append(chip);
    }
    dd.append(chipWrap);
    row.append(dt, dd);
    return row;
  }

  function makePathItem(targetId, isUpgrade = false) {
    const targetSpec = pack?.models?.[targetId];
    if (targetSpec && hasPrices(targetSpec)) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = `spec-path-btn${isUpgrade ? ' path-upgrade' : ''}`;
      btn.dataset.switchModel = targetId;
      const idEl = document.createElement('span');
      idEl.className = 'spec-path-id';
      idEl.textContent = targetId;
      const metaEl = document.createElement('span');
      metaEl.className = 'spec-path-meta';
      metaEl.textContent = `${money(targetSpec.input_per_1m)} / ${money(targetSpec.output_per_1m)} →`;
      btn.append(idEl, metaEl);
      btn.addEventListener('click', () => selectModelFromDetails(targetId));
      return btn;
    }
    const item = document.createElement('span');
    item.className = 'spec-path-static';
    item.textContent = targetId;
    return item;
  }

  function renderModelDetails(modelId, spec, averageInput = 0) {
    elements.modelDetailsPanel.hidden = false;
    text(elements.modelDetailsTitle, modelId);
    const subtitleParts = [
      spec.provider ? `Provider: ${providerLabel(spec.provider)}` : '',
      spec.tier ? `Tier: ${titleCase(spec.tier)}` : '',
      spec.model_family ? `Family: ${spec.model_family}` : '',
      spec.region_scope ? `Region: ${titleCase(spec.region_scope)}` : '',
    ].filter(Boolean);
    text(elements.modelDetailsSubtitle, subtitleParts.join(' · '));

    const isDeprecated = spec.status === 'deprecated';
    elements.modelStatusBadge.hidden = false;
    elements.modelStatusBadge.className = `model-status-badge ${isDeprecated ? 'status-deprecated' : 'status-active'}`;
    text(elements.modelStatusBadge, isDeprecated ? 'Deprecated' : 'Active');

    const sections = [];

    // 1. Pricing (per 1M tokens)
    const pricingSection = makeSpecSection('Pricing (per 1M tokens)');
    const rateGrid = document.createElement('div');
    rateGrid.className = 'spec-pricing-grid';
    rateGrid.append(
      makeRateTile('Input', money(spec.input_per_1m)),
      makeRateTile('Output', money(spec.output_per_1m)),
    );
    if (Number.isFinite(spec.cached_input_per_1m)) {
      rateGrid.append(makeRateTile('Cache read', money(spec.cached_input_per_1m)));
    }
    if (Number.isFinite(spec.cache_write_per_1m)) {
      rateGrid.append(makeRateTile('Cache write', money(spec.cache_write_per_1m)));
    }
    if (spec.supports_batch === true) {
      const batchText = Number.isFinite(spec.batch_discount_pct) ? `${spec.batch_discount_pct}% off` : 'Supported';
      rateGrid.append(makeRateTile('Batch API', batchText));
    }
    pricingSection.append(rateGrid);

    if (Number.isFinite(spec.long_context_threshold_tokens) && spec.long_context_threshold_tokens > 0) {
      const active = Number.isFinite(averageInput) && averageInput > spec.long_context_threshold_tokens;
      const box = document.createElement('div');
      box.className = `spec-long-context${active ? ' is-active' : ''}`;
      const head = document.createElement('div');
      head.className = 'spec-long-context-head';
      const headTitle = document.createElement('span');
      headTitle.textContent = `Long-context tier (> ${formatCompact(spec.long_context_threshold_tokens)} in)`;
      head.append(headTitle);
      if (active) {
        const tag = document.createElement('span');
        tag.className = 'spec-active-tag';
        tag.textContent = 'Active';
        head.append(tag);
      }
      const rates = document.createElement('div');
      rates.className = 'spec-long-context-rates';
      const addRatePair = (label, value) => {
        if (!Number.isFinite(value)) return;
        const span = document.createElement('span');
        span.textContent = `${label} `;
        const strong = document.createElement('strong');
        strong.textContent = money(value);
        span.append(strong);
        rates.append(span);
      };
      addRatePair('In', spec.long_context_input_per_1m);
      addRatePair('Out', spec.long_context_output_per_1m);
      addRatePair('Cache read', spec.long_context_cached_input_per_1m);
      addRatePair('Cache write', spec.long_context_cache_write_per_1m);
      box.append(head, rates);
      pricingSection.append(box);
    }
    sections.push(pricingSection);

    // 2. Specs & capabilities
    const dl = document.createElement('dl');
    dl.className = 'spec-dl';
    if (Number.isFinite(spec.max_context_tokens) && spec.max_context_tokens > 0) {
      dl.append(makeSpecRow('Context window', `${formatCompact(spec.max_context_tokens)} tokens`));
    }
    if (Number.isFinite(spec.min_cache_tokens) && spec.min_cache_tokens > 0) {
      dl.append(makeSpecRow('Min cache', `${spec.min_cache_tokens.toLocaleString('en-US')} tokens`));
    }
    if (spec.supports_reasoning === true) {
      const levels = Array.isArray(spec.reasoning_effort_levels) ? spec.reasoning_effort_levels : [];
      dl.append(makeSpecRow('Reasoning', levels.length ? levels.join(' / ') : 'Supported'));
    }
    const features = [];
    if (spec.supports_prompt_caching === true) features.push('Prompt caching');
    if (spec.supports_tool_calling === true) features.push('Tool calling');
    if (spec.supports_structured_outputs === true) features.push('JSON Schema');
    if (spec.supports_batch === true) features.push('Batch API');
    if (features.length) dl.append(makeChipRow('Features', features));
    if (Array.isArray(spec.supported_apis) && spec.supported_apis.length) {
      dl.append(makeChipRow('Supported APIs', spec.supported_apis));
    }
    if (Array.isArray(spec.best_for_tags) && spec.best_for_tags.length) {
      dl.append(makeChipRow('Best for', spec.best_for_tags.map((tag) => tag.replace(/_/g, ' '))));
    }
    if (spec.release_date) dl.append(makeSpecRow('Released', spec.release_date));
    if (spec.deprecated_date) dl.append(makeSpecRow('Deprecated', spec.deprecated_date, 'spec-warning'));
    if (spec.canonical_model && spec.canonical_model !== modelId) {
      dl.append(makeSpecRow('Canonical ID', spec.canonical_model));
    }
    if (dl.children.length) {
      const specSection = makeSpecSection('Specs & capabilities');
      specSection.append(dl);
      sections.push(specSection);
    }

    // 3. Upgrade & downgrade paths
    const hasUpgrade = typeof spec.lossless_replacement === 'string' && spec.lossless_replacement.trim() !== '';
    const downgrades = Array.isArray(spec.downgrade_candidates) ? spec.downgrade_candidates.filter(Boolean) : [];
    if (hasUpgrade || downgrades.length) {
      const pathSection = makeSpecSection('Upgrade & downgrade paths');
      if (hasUpgrade) {
        const group = document.createElement('div');
        group.className = 'spec-path-group';
        const label = document.createElement('span');
        label.className = 'spec-path-label';
        label.textContent = 'Lossless upgrade';
        const list = document.createElement('div');
        list.className = 'spec-path-list';
        list.append(makePathItem(spec.lossless_replacement.trim(), true));
        group.append(label, list);
        pathSection.append(group);
      }
      if (downgrades.length) {
        const group = document.createElement('div');
        group.className = 'spec-path-group';
        const label = document.createElement('span');
        label.className = 'spec-path-label';
        label.textContent = 'Downgrade candidates';
        const list = document.createElement('div');
        list.className = 'spec-path-list';
        for (const candidate of downgrades) list.append(makePathItem(candidate, false));
        group.append(label, list);
        pathSection.append(group);
      }
      sections.push(pathSection);
    }

    const compareLink = document.createElement('a');
    compareLink.className = 'spec-compare-link';
    compareLink.href = `../compare/?base=${encodeURIComponent(modelId)}`;
    compareLink.textContent = 'Compare same-tier alternatives →';
    sections.push(compareLink);

    elements.modelDetailsBody.replaceChildren(...sections);
  }

  function drawActionList(container, recommendations, emptyMessage, totalUsd = 0) {
    container.replaceChildren();
    if (!recommendations.length) {
      const empty = document.createElement('p');
      empty.className = 'empty-state';
      empty.textContent = emptyMessage;
      container.append(empty);
      return;
    }
    for (const rec of recommendations) {
      const card = document.createElement('article');
      card.className = `action-card ${rec.tier === 1 ? 'tier-one-card' : 'tier-two-card'}${rec.rule_id === 'deprecated_model' ? ' warning-card' : ''}`;
      const top = document.createElement('div');
      top.className = 'action-topline';
      const titleWrap = document.createElement('span');
      titleWrap.className = 'action-title-wrap';
      if (rec.rule_code) {
        const code = document.createElement('span');
        code.className = 'action-code';
        code.textContent = rec.rule_code;
        titleWrap.append(code);
      }
      const name = document.createElement('span');
      name.className = 'action-name';
      name.textContent = rec.title;
      titleWrap.append(name);
      top.append(titleWrap);
      if (Number.isFinite(rec.est_savings_usd)) {
        const savings = document.createElement('span');
        savings.className = 'action-savings';
        const pctNum = totalUsd > 0 ? (rec.est_savings_usd / totalUsd) * 100 : rec.est_savings_pct;
        const pct = Number.isFinite(pctNum) ? ` (-${pctNum.toFixed(1)}%)` : '';
        savings.textContent = `-${money(rec.est_savings_usd)} / mo${pct}`;
        top.append(savings);
      } else if (rec.rule_id === 'deprecated_model') {
        const badge = document.createElement('span');
        badge.className = 'action-savings action-warning';
        badge.textContent = 'Deprecated';
        top.append(badge);
      } else if (rec.rule_id === 'overthinking_effort') {
        const badge = document.createElement('span');
        badge.className = 'action-savings action-warning';
        badge.textContent = 'Thinking effort';
        top.append(badge);
      }
      const detail = document.createElement('p');
      detail.className = 'action-detail';
      detail.textContent = rec.detail;
      card.append(top, detail);
      container.append(card);
    }
  }

  function nearestStepIndex(steps, value) {
    let bestIdx = 0;
    let bestDiff = Math.abs(steps[0] - value);
    for (let i = 1; i < steps.length; i++) {
      const diff = Math.abs(steps[i] - value);
      if (diff < bestDiff) {
        bestDiff = diff;
        bestIdx = i;
      }
    }
    return bestIdx;
  }

  function syncVolumeSliders() {
    for (const [inputId, cfg] of Object.entries(VOLUME_SLIDERS)) {
      const slider = elements[cfg.sliderId];
      slider.max = String(cfg.steps.length - 1);
      slider.value = String(nearestStepIndex(cfg.steps, safeNumber(elements[inputId])));
    }
  }

  function updateCalculator(preferredEffort) {
    const model = elements.modelSelect.value;
    const spec = currentSpec();
    if (!spec || !hasPrices(spec)) return;
    syncVolumeSliders();
    syncReasoningControls(spec, preferredEffort);
    const { calls, averageInput, averageOutput, cachePct, reasoningPct, reasoningEffort } = getInputs();
    const req = {
      model,
      calls,
      avg_in: averageInput,
      avg_out: averageOutput,
      cache_pct: cachePct,
      reasoning_pct: reasoningPct,
      reasoning_effort: reasoningEffort,
    };
    const result = JSON.parse(globalThis.ashlineWasm.evaluate(JSON.stringify(req)));
    if (result.error) throw new Error(result.error);
    const breakdown = result.breakdown;

    text(elements.cacheValue, `${cachePct}%`);
    text(elements.reasoningValue, `${reasoningPct}%`);
    text(elements.totalIn, `${formatCompact(breakdown.total_in)} tokens`);
    text(elements.totalOut, `${formatCompact(breakdown.total_out)} tokens`);
    text(elements.baselineCost, money(breakdown.total_usd));
    text(elements.annualCost, `≈ ${money(breakdown.total_usd * 12)} / year`);
    text(elements.uncachedCost, money(breakdown.uncached_usd));
    text(elements.cachedCost, money(breakdown.cached_usd));
    text(elements.outputCost, money(breakdown.output_usd));
    const showReasoningSpend = spec.supports_reasoning === true && breakdown.reasoning_output_usd > 0;
    elements.reasoningCostRow.hidden = !showReasoningSpend;
    text(elements.reasoningCost, showReasoningSpend ? `${money(breakdown.reasoning_output_usd)} (${reasoningPct}% of output)` : '');
    text(elements.currencyBadge, result.currency || pack.currency || 'USD');
    const longCtxActive = Number.isFinite(spec.long_context_threshold_tokens) &&
      spec.long_context_threshold_tokens > 0 &&
      averageInput > spec.long_context_threshold_tokens &&
      Number.isFinite(spec.long_context_input_per_1m) &&
      Number.isFinite(spec.long_context_output_per_1m);
    if (longCtxActive) {
      text(
        elements.modelPriceHint,
        `Long-context tier active (> ${formatCompact(spec.long_context_threshold_tokens)}): Input ${money(spec.long_context_input_per_1m)} / 1M · Output ${money(spec.long_context_output_per_1m)} / 1M`,
      );
    } else {
      text(elements.modelPriceHint, `Input ${money(spec.input_per_1m)} / 1M · Output ${money(spec.output_per_1m)} / 1M${spec.supports_prompt_caching === true && Number.isFinite(spec.cached_input_per_1m) ? ` · Cached ${money(spec.cached_input_per_1m)} / 1M` : ''}`);
    }
    renderCapabilities(spec, averageInput);
    renderModelDetails(model, spec, averageInput);
    const tierOne = result.tier_one || [];
    const tierTwo = result.tier_two || [];
    drawActionList(elements.tierOne, tierOne, 'No lower-risk savings rule is available for this workload.', breakdown.total_usd);
    drawActionList(elements.tierTwo, tierTwo, 'No cheaper downgrade candidate is listed for this model.', breakdown.total_usd);
    syncUrl();
  }

  function syncUrl() {
    const url = new URL(window.location.href);
    const spec = currentSpec();
    const supportsReasoning = spec?.supports_reasoning === true;
    const reasoningPct = supportsReasoning ? Math.min(95, safeNumber(elements.reasoningPct)) : 0;
    const reasoningEffort = supportsReasoning ? (elements.reasoningEffort.value || '').trim() : '';
    const values = {
      model: elements.modelSelect.value,
      calls: String(safeNumber(elements.calls)),
      in: String(safeNumber(elements.avgIn)),
      out: String(safeNumber(elements.avgOut)),
      cache: String(Math.min(90, safeNumber(elements.cachePct))),
    };
    for (const [key, value] of Object.entries(values)) url.searchParams.set(key, value);
    if (reasoningPct > 0) url.searchParams.set('reasoning', String(reasoningPct));
    else url.searchParams.delete('reasoning');
    if (reasoningEffort) url.searchParams.set('effort', reasoningEffort);
    else url.searchParams.delete('effort');
    window.history.replaceState(null, '', `${url.pathname}${url.search}${url.hash}`);
  }

  function restoreUrlState() {
    const params = new URLSearchParams(window.location.search);
    const model = params.get('model');
    if (model && pack.models[model]) {
      elements.providerFilter.value = 'all';
      populateModelSelect(model);
    }
    const hasUsageParams = ['calls', 'in', 'out', 'cache', 'reasoning', 'effort'].some((key) => params.has(key));
    if (!model && !hasUsageParams) return;
    const numberParams = [
      ['calls', elements.calls, 100000, MAX_SAFE_TOKENS],
      ['in', elements.avgIn, 4000, MAX_SAFE_TOKENS],
      ['out', elements.avgOut, 400, MAX_SAFE_TOKENS],
      ['cache', elements.cachePct, 0, 90],
      ['reasoning', elements.reasoningPct, 0, 95],
    ];
    for (const [key, element, fallback, max] of numberParams) {
      const raw = params.get(key);
      if (raw !== null && raw.trim() !== '' && Number.isFinite(Number(raw)) && Number(raw) >= 0) {
        element.value = String(Math.min(Math.floor(Number(raw)), max));
      } else if (raw !== null) {
        element.value = String(fallback);
      }
    }
    const effort = params.get('effort');
    if (effort !== null) {
      syncReasoningControls(currentSpec(), effort.trim());
    }
  }

  function applyPreset(name) {
    const preset = presets[name];
    if (!preset) return;
    let model = preset.models.find((candidate) => pack.models[candidate]);
    if (!model && preset.reasoningPct > 0) {
      model = modelEntries.find(([, spec]) =>
        spec.supports_reasoning === true && Array.isArray(spec.reasoning_effort_levels) && spec.reasoning_effort_levels.length >= 2)?.[0];
    }
    model = model || modelEntries[0]?.[0];
    if (!model) return;
    elements.providerFilter.value = 'all';
    elements.calls.value = String(preset.calls);
    elements.avgIn.value = String(preset.avgIn);
    elements.avgOut.value = String(preset.avgOut);
    elements.cachePct.value = String(preset.cache);
    elements.reasoningPct.value = String(preset.reasoningPct || 0);
    document.querySelectorAll('[data-preset]').forEach((button) => {
      const selected = button.dataset.preset === name;
      button.setAttribute('aria-pressed', String(selected));
    });
    populateModelSelect(model);
    if (preset.reasoningEffort) {
      updateCalculator(preset.reasoningEffort);
    }
  }

  async function copyText(value) {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(value);
      return;
    }
    const temporary = document.createElement('textarea');
    temporary.value = value;
    temporary.setAttribute('readonly', '');
    temporary.style.position = 'fixed';
    temporary.style.opacity = '0';
    document.body.append(temporary);
    temporary.select();
    const copied = document.execCommand('copy');
    temporary.remove();
    if (!copied) throw new Error('Clipboard access is unavailable');
  }

  async function copyShareLink(triggerButton) {
    syncUrl();
    const isSecondaryButton = triggerButton && triggerButton !== elements.copyShare;
    try {
      await copyText(window.location.href);
      if (isSecondaryButton) {
        const original = triggerButton.textContent;
        text(triggerButton, 'Link copied');
        window.setTimeout(() => text(triggerButton, original), 1600);
      } else {
        text(elements.copyStatus, 'Link copied — ready to share with engineering');
      }
    } catch {
      if (isSecondaryButton) {
        const original = triggerButton.textContent;
        text(triggerButton, 'Copy failed');
        window.setTimeout(() => text(triggerButton, original), 1600);
      } else {
        text(elements.copyStatus, 'Could not copy. Copy the URL from your address bar.');
      }
    }
  }

  function bindEvents() {
    document.querySelectorAll('[data-preset]').forEach((button) => button.addEventListener('click', () => applyPreset(button.dataset.preset)));
    ['calls', 'avgIn', 'avgOut', 'cachePct', 'reasoningPct'].forEach((id) => elements[id].addEventListener('input', () => updateCalculator()));
    for (const [inputId, cfg] of Object.entries(VOLUME_SLIDERS)) {
      elements[cfg.sliderId].addEventListener('input', () => {
        elements[inputId].value = String(cfg.steps[Number(elements[cfg.sliderId].value)] ?? 0);
        updateCalculator();
      });
    }
    elements.reasoningEffort.addEventListener('change', () => updateCalculator());
    elements.providerFilter.addEventListener('change', () => populateModelSelect());
    elements.modelSelect.addEventListener('change', () => updateCalculator());
    elements.copyShare.addEventListener('click', () => copyShareLink(elements.copyShare));
    elements.engineShareBtn.addEventListener('click', () => copyShareLink(elements.engineShareBtn));
    elements.ctaShareBtn.addEventListener('click', () => copyShareLink(elements.ctaShareBtn));
    document.querySelectorAll('[data-copy]').forEach((button) => button.addEventListener('click', async () => {
      const original = button.textContent;
      try {
        await copyText(button.dataset.copy);
        text(button, 'Copied');
        window.setTimeout(() => text(button, original), 1400);
      } catch {
        text(button, 'Copy failed');
        window.setTimeout(() => text(button, original), 1400);
      }
    }));
    elements.retryLoad.addEventListener('click', () => {
      Promise.all([fetchPack(), initWasm()]).then(([rawPackText]) => loadPack(rawPackText)).catch((error) => {
        console.error('Unable to reload Ashline calculator:', error);
      });
    });
    elements.calculatorForm.addEventListener('submit', (event) => event.preventDefault());
  }

  async function loadPack(rawPackText) {
    elements.loadError.hidden = true;
    elements.modelSelect.disabled = true;
    text(elements.packMeta, 'Loading current model pricing…');
    try {
      const data = JSON.parse(rawPackText);
      if (!data || data.schema_version !== '1' || !data.models || typeof data.models !== 'object') throw new Error('Pricing pack has an unsupported shape');
      if (!globalThis.ashlineWasm) await initWasm();
      const loaded = globalThis.ashlineWasm.loadPack(rawPackText);
      if (!loaded.ok) throw new Error(loaded.error || 'WASM rejected pricing pack');
      wasmReady = true;
      pack = data;
      modelEntries = Object.entries(pack.models)
        .filter(([, spec]) => spec && typeof spec.provider === 'string' && hasPrices(spec))
        .sort(([a], [b]) => a.localeCompare(b));
      if (!modelEntries.length) throw new Error('Pricing pack has no priced models');
      populateProviderFilters();
      const params = new URLSearchParams(window.location.search);
      const requestedModel = params.get('model');
      if (requestedModel && pack.models[requestedModel]) {
        populateModelSelect(requestedModel);
        restoreUrlState();
        updateCalculator();
      } else {
        applyPreset('coding');
      }
      const generated = pack.generated_at ? new Date(pack.generated_at) : null;
      const updated = generated && !Number.isNaN(generated.getTime()) ? generated.toLocaleString() : 'date unavailable';
      text(elements.packMeta, `Pricing pack ${pack.pack_version || 'unknown'} · ${modelEntries.length} models · Updated ${updated} · ${pack.currency || 'USD'}`);
      elements.loadError.hidden = true;
    } catch (error) {
      console.error('Unable to initialize Ashline model calculator:', error);
      if (pack) {
        elements.loadError.hidden = true;
        text(elements.packMeta, 'Pricing loaded, but the calculator could not be initialized. See the browser console for details.');
        return;
      }
      console.error('Unable to load Ashline model pricing:', error);
      elements.loadError.hidden = false;
      text(elements.packMeta, 'Pricing data unavailable');
      drawActionList(elements.tierOne, [], 'Pricing data is unavailable.');
      drawActionList(elements.tierTwo, [], 'Pricing data is unavailable.');
      elements.modelSelect.disabled = true;
    }
  }

  function start() {
    try {
      initElements();
      bindEvents();
      Promise.all([fetchPack(), initWasm()]).then(([rawPackText]) => loadPack(rawPackText)).catch((error) => {
        console.error('Unable to initialize Ashline calculator:', error);
        elements.loadError.hidden = false;
        text(elements.packMeta, 'Pricing data unavailable');
      });
    } catch (error) {
      console.error('Unable to initialize Ashline calculator:', error);
    }
  }

  async function initWasm() {
    if (wasmReady && globalThis.ashlineWasm) return;
    if (wasmPromise) return wasmPromise;
    wasmPromise = initializeWasm();
    try {
      await wasmPromise;
      wasmReady = true;
    } finally {
      wasmPromise = null;
    }
  }

  async function initializeWasm() {
    if (typeof Go !== 'function') throw new Error('Go WebAssembly runtime is unavailable');
    const go = new Go();
    let result;
    try {
      result = await WebAssembly.instantiateStreaming(fetch('ashline.wasm'), go.importObject);
    } catch {
      const response = await fetch('ashline.wasm');
      if (!response.ok) throw new Error(`Calculator WASM returned HTTP ${response.status}`);
      result = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
    }
    void go.run(result.instance);
    await new Promise((resolve, reject) => {
      const deadline = Date.now() + 5000;
      const check = () => {
        if (globalThis.ashlineWasm) resolve();
        else if (Date.now() >= deadline) reject(new Error('Calculator WASM did not initialize'));
        else setTimeout(check, 10);
      };
      check();
    });
  }

  async function fetchPack() {
    const response = await fetch(DATA_URL, { cache: 'no-cache' });
    if (!response.ok) throw new Error(`Pricing pack returned HTTP ${response.status}`);
    return response.text();
  }

  if (typeof module !== 'undefined' && module.exports && typeof process !== 'undefined' && process.env.ASHLINE_MODELS_TEST === '1') {
    module.exports = {
      renderCapabilities,
      renderModelDetails,
      start,
      initElements,
      updateCalculator,
      setTestData(data, raw = JSON.stringify(data)) {
        pack = data;
        modelEntries = Object.entries(data.models).filter(([, spec]) => spec && typeof spec.provider === 'string' && hasPrices(spec));
        globalThis.ashlineWasm.loadPack(raw);
      },
    };
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true });
  else start();
})();
