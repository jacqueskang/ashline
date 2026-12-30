(function () {
  var INSTALL_CMDS = {
    cli: "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/scripts/install.sh | sh",
    python: "pip install ashline"
  };
  var activeInstall = "cli";

  var TERM_DATA = {
    feature: {
      cmd: "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze -",
      html:
        '<span class="c-dim">Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z\n' +
        'Source: examples/demo.jsonl  |  Grouped by: feature  |  Currency: USD\n' +
        'Intel: 2026-12-29 (cached)</span>\n\n' +
        '<span class="c-muted">FEATURE           CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE</span>\n' +
        '<span class="c-dim">------------------------------------------------------------------------</span>\n' +
        'contract-review     136   15.83M / 840.40K      63%     $172.60    66.6%\n' +
        'doc-summary         105   18.37M / 887.69K      66%      $36.66    14.1%\n' +
        'refund-triage       126    11.09M / 13.93K       1%      $27.72    10.7%\n' +
        '<span class="c-amber">(unattributed)       31    2.75M / 117.81K      24%      $21.61     8.3%</span>\n' +
        'rag-search           56     2.85M / 74.80K      69%       $0.67     0.3%\n' +
        '<span class="c-dim">------------------------------------------------------------------------</span>\n' +
        '<span class="c-bold">TOTAL               454     50.89M / 1.93M      49%     $259.26   100.0%</span>\n\n' +
        '<span class="c-muted">Summary</span>\n' +
        '  Calls: 454 (errors: 8, timeouts: 3)  |  Unattributed: 8.3% ($21.61)\n\n' +
        '<span class="c-green">Tier 1 recommendations (safe quick wins)</span>\n' +
        '<span class="c-muted">FEATURE          ACTION                                                                       EST. SAVINGS</span>\n' +
        '<span class="c-dim">----------------------------------------------------------------------------------------------------------</span>\n' +
        'contract-review  <span class="c-green">[ASH101]</span> Switch claude-opus-4-1-20250805 → claude-opus-5-6              <span class="c-green">-$128.57 (-49.6%)</span>\n' +
        'refund-triage    <span class="c-green">[ASH105]</span> Consider Batch API (gpt-4o-2024-08-06)                           <span class="c-green">-$13.86 (-5.3%)</span>\n' +
        'doc-summary      <span class="c-green">[ASH101]</span> Switch claude-3-5-sonnet-20241022 → claude-sonnet-5-6            <span class="c-green">-$13.44 (-5.2%)</span>\n' +
        '<span class="c-amber">(unattributed)</span>   <span class="c-green">[ASH101]</span> Switch claude-opus-4-1-20250805 → claude-opus-5-6                <span class="c-green">-$12.59 (-4.9%)</span>\n' +
        'refund-triage    <span class="c-green">[ASH103]</span> Enable prompt caching (gpt-4o-2024-08-06)                         <span class="c-green">-$6.79 (-2.6%)</span>\n' +
        'refund-triage    <span class="c-green">[ASH101]</span> Switch gpt-4o-2024-08-06 → gpt-4.1                                <span class="c-green">-$5.60 (-2.2%)</span>\n' +
        '<span class="c-amber">(unattributed)</span>   <span class="c-green">[ASH101]</span> Switch claude-sonnet-4-5-20250929 → claude-sonnet-5-6             <span class="c-green">-$1.17 (-0.4%)</span>\n' +
        'rag-search       <span class="c-green">[ASH105]</span> Consider Batch API (gpt-4.1-mini-2025-04-14)                      <span class="c-green">-$0.34 (-0.1%)</span>\n' +
        '<span class="c-amber">(unattributed)</span>   <span class="c-green">[ASH101]</span> Switch openai/gpt-4o → openrouter/gpt-4.1                         <span class="c-green">-$0.23 (-0.1%)</span>\n' +
        'rag-search       <span class="c-green">[ASH102]</span> Migrate deprecated model gpt-4.1-mini-2025-04-14                      <span class="c-amber">Deprecated</span>\n' +
        'refund-triage    <span class="c-green">[ASH107]</span> Investigate excessive retries or failures (gpt-4o-2024-08-06)        <span class="c-rose">Reliability</span>\n\n' +
        '<span class="c-amber">Tier 2 recommendations (verify quality first)</span>\n' +
        '<span class="c-muted">FEATURE        ACTION                                                  EST. SAVINGS</span>\n' +
        '<span class="c-dim">-----------------------------------------------------------------------------------</span>\n' +
        'refund-triage  <span class="c-amber">[ASH201]</span> Downgrade gpt-4o-2024-08-06 → gpt-4o-mini  <span class="c-amber">-$26.06 (-10.1%)</span>\n\n' +
        '<span class="c-dim">Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules</span>'
    },
    both: {
      cmd: "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze - --by feature,model",
      html:
        '<span class="c-dim">Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z\n' +
        'Source: examples/demo.jsonl  |  Grouped by: feature,model  |  Currency: USD\n' +
        'Intel: 2026-12-23.2 (embedded)</span>\n\n' +
        '<span class="c-muted">FEATURE           MODEL                        PROVIDER     CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE</span>\n' +
        '<span class="c-dim">------------------------------------------------------------------------------------------------------------------</span>\n' +
        'contract-review   <span class="c-indigo">claude-opus-4-1-20250805</span>     anthropic      136   15.83M / 840.40K      63%     $172.60    66.6%\n' +
        'doc-summary       <span class="c-indigo">claude-3-5-sonnet-20241022</span>   anthropic      105   18.37M / 887.69K      66%      $36.66    14.1%\n' +
        'refund-triage     <span class="c-cyan">gpt-4o-2024-08-06</span>            openai         126    11.09M / 13.93K       1%      $27.72    10.7%\n' +
        '<span class="c-amber">(unattributed)    claude-opus-4-1-20250805     anthropic        9     1.15M / 55.93K      28%      $17.08     6.6%</span>\n' +
        '<span class="c-amber">(unattributed)    claude-sonnet-4-5-20250929   anthropic       13     1.19M / 50.02K      29%       $3.39     1.3%</span>\n' +
        '<span class="c-amber">(unattributed)    openai/gpt-4o                openrouter       9   405.75K / 11.86K       0%       $1.13     0.4%</span>\n' +
        'rag-search        <span class="c-green">gpt-4.1-mini-2025-04-14</span>      openai          56     2.85M / 74.80K      69%       $0.67     0.3%\n' +
        '<span class="c-dim">------------------------------------------------------------------------------------------------------------------</span>\n' +
        '<span class="c-bold">TOTAL                                                         454     50.89M / 1.93M      49%     $259.26   100.0%</span>\n\n' +
        '<span class="c-muted">Summary</span>\n' +
        '  Calls: 454 (errors: 8, timeouts: 3)  |  Unattributed: 8.3% ($21.61)\n' +
        '  <span class="c-dim">Tip: wrap unattributed call sites with ashline.context(feature="...") to close blind spots.</span>'
    },
    focus: {
      cmd: "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze - --format focus",
      html:
        '<span class="c-muted">ChargePeriodStart,ChargePeriodEnd,ServiceProviderName,ServiceCategory,ServiceName,ChargeCategory,SkuId,ResourceName,BillingCurrency,BilledCost,EffectiveCost,ConsumedQuantity,ConsumedUnit,Tags,x_AshlineCostBasis,x_AshlineCalls,x_AshlineTokensIn,x_AshlineTokensOut,x_AshlineTokensCached</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-indigo">anthropic</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>anthropic:claude-3-5-sonnet-20241022<span class="c-dim">,support-bot,USD,,</span><span class="c-green">5.305743</span><span class="c-dim">,2822583,Tokens,</span><span class="c-str">"{""app_id"":""support-bot"",""feature"":""doc-summary"",""team"":""knowledge""}"</span><span class="c-dim">,estimated,15,2696854,125729,1790108</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-indigo">anthropic</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>anthropic:claude-opus-4-1-20250805<span class="c-dim">,legal-copilot,USD,,</span><span class="c-green">28.526963</span><span class="c-dim">,2778443,Tokens,</span><span class="c-str">"{""app_id"":""legal-copilot"",""feature"":""contract-review"",""team"":""legal""}"</span><span class="c-dim">,estimated,22,2638474,139969,1678653</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-indigo">anthropic</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>anthropic:claude-opus-4-1-20250805<span class="c-dim">,legal-copilot,USD,,</span><span class="c-green">3.901911</span><span class="c-dim">,270997,Tokens,</span><span class="c-str">"{""app_id"":""legal-copilot""}"</span><span class="c-dim">,estimated,2,258544,12453,67424</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-indigo">anthropic</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>anthropic:claude-sonnet-4-5-20250929<span class="c-dim">,legal-copilot,USD,,</span><span class="c-green">0.548553</span><span class="c-dim">,204162,Tokens,</span><span class="c-str">"{""app_id"":""legal-copilot""}"</span><span class="c-dim">,estimated,2,196667,7495,56990</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-cyan">openai</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>openai:gpt-4.1-mini-2025-04-14<span class="c-dim">,support-bot,USD,,</span><span class="c-green">0.103977</span><span class="c-dim">,442835,Tokens,</span><span class="c-str">"{""app_id"":""support-bot"",""feature"":""rag-search"",""team"":""platform""}"</span><span class="c-dim">,estimated,8,431099,11736,290800</span>\n' +
        '<span class="c-dim">2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,</span><span class="c-cyan">openai</span><span class="c-dim">,AI and Machine Learning,LLM API,Usage,</span>openai:gpt-4o-2024-08-06<span class="c-dim">,support-bot,USD,,</span><span class="c-green">4.174527</span><span class="c-dim">,1672269,Tokens,</span><span class="c-str">"{""app_id"":""support-bot"",""feature"":""refund-triage"",""team"":""support""}"</span><span class="c-dim">,estimated,18,1670187,2082,17408</span>\n\n' +
        '<span class="c-cyan"># FOCUS 1.5 compliant (first 6 daily rollup rows shown):</span> uses ServiceProviderName; BilledCost stays empty until real invoice reconciliation.'
    },
    json: {
      cmd: "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo.jsonl | ashline analyze - --format json",
      html:
        '{\n' +
        '  <span class="c-key">"source"</span>: <span class="c-str">"examples/demo.jsonl"</span>,\n' +
        '  <span class="c-key">"grouped_by"</span>: <span class="c-str">"feature"</span>,\n' +
        '  <span class="c-key">"currency"</span>: <span class="c-str">"USD"</span>,\n' +
        '  <span class="c-key">"intel"</span>: {\n' +
        '    <span class="c-key">"pack_version"</span>: <span class="c-str">"2026-12-23.2"</span>,\n' +
        '    <span class="c-key">"generated_at"</span>: <span class="c-str">"2026-12-23T17:10:00Z"</span>,\n' +
        '    <span class="c-key">"source"</span>: <span class="c-str">"embedded"</span>\n' +
        '  },\n' +
        '  <span class="c-key">"time_start"</span>: <span class="c-str">"2026-12-17T02:05:46Z"</span>,\n' +
        '  <span class="c-key">"time_end"</span>: <span class="c-str">"2026-12-23T21:57:24Z"</span>,\n' +
        '  <span class="c-key">"rows"</span>: [\n' +
        '    {\n' +
        '      <span class="c-key">"feature"</span>: <span class="c-str">"contract-review"</span>,\n' +
        '      <span class="c-key">"calls"</span>: <span class="c-num">136</span>,\n' +
        '      <span class="c-key">"tokens_in"</span>: <span class="c-num">15830125</span>,\n' +
        '      <span class="c-key">"tokens_out"</span>: <span class="c-num">840402</span>,\n' +
        '      <span class="c-key">"tokens_cached"</span>: <span class="c-num">9952145</span>,\n' +
        '      <span class="c-key">"cached_pct"</span>: <span class="c-num">62.86839175306576</span>,\n' +
        '      <span class="c-key">"est_cost_usd"</span>: <span class="c-num">172.60293</span>,\n' +
        '      <span class="c-key">"share_pct"</span>: <span class="c-num">66.57432883007515</span>,\n' +
        '      <span class="c-key">"priced"</span>: <span class="c-num">true</span>,\n' +
        '      <span class="c-key">"unpriced_calls"</span>: <span class="c-num">0</span>\n' +
        '    },\n' +
        '    <span class="c-dim">/* + doc-summary, refund-triage, (unattributed), rag-search, totals, recommendations */</span>\n' +
        '  ]\n' +
        '}'
    }
  };

  var SDK_DATA = {
    otel_genai:
      '<span class="syn-cm"># Zero SDK, zero code changes — works with OpenLLMetry, OpenInference, Logfire &amp; any OTel SDK</span>\n' +
      '<span class="syn-cm"># Prompts/messages are ignored in memory (never stored or printed).</span>\n' +
      'ashline analyze ./otel-traces.json.gz --otel-genai --by app_id,model\n\n' +
      '<span class="syn-cm"># Optionally map a custom span attribute to feature (defaults: agent/workflow name)</span>\n' +
      'ashline analyze ./otel-traces.json.gz --otel-genai \\\n' +
      '  --otel-feature-attr app.feature --by feature,model\n\n' +
      '<span class="syn-cm"># Export FOCUS 1.5 CSV directly from existing OTel exports</span>\n' +
      'ashline analyze ./otel-traces.json.gz --otel-genai --format focus &gt; costs.focus.csv',
    openai:
      '<span class="syn-kw">from</span> openai <span class="syn-kw">import</span> OpenAI\n' +
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Auto-detects provider from base_url (DeepSeek, xAI, OpenRouter, etc.)</span>\n' +
      'client = ashline.<span class="syn-fn">wrap</span>(OpenAI(), app_id=<span class="syn-str">"support-bot"</span>)\n\n' +
      '<span class="syn-cm"># Tag any feature (works in both sync "with" and async "async with")</span>\n' +
      '<span class="syn-kw">with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"refund-triage"</span>, session_id=<span class="syn-str">"sess_123"</span>):\n' +
      '    client.chat.completions.<span class="syn-fn">create</span>(model=<span class="syn-str">"gpt-4o"</span>, messages=[...])\n' +
      '    client.responses.<span class="syn-fn">create</span>(model=<span class="syn-str">"gpt-4.1-mini"</span>, input=<span class="syn-str">"..."</span>)',
    langchain:
      '<span class="syn-kw">import</span> ashline\n' +
      '<span class="syn-kw">from</span> langchain_openai <span class="syn-kw">import</span> ChatOpenAI\n\n' +
      '<span class="syn-cm"># Auto-instruments installed SDKs (or pass "openai" to scope); undo with uninstrument()</span>\n' +
      'ashline.<span class="syn-fn">instrument</span>(app_id=<span class="syn-str">"support-agent"</span>)\n\n' +
      'llm = <span class="syn-fn">ChatOpenAI</span>(model=<span class="syn-str">"gpt-4.1-mini"</span>, stream_usage=<span class="syn-kw">True</span>)\n' +
      '<span class="syn-kw">with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"refund-reply"</span>, session_id=<span class="syn-str">"sess_123"</span>):\n' +
      '    llm.<span class="syn-fn">invoke</span>(<span class="syn-str">"Draft a concise refund confirmation."</span>)',
    maf:
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Microsoft Agent Framework — auto-instruments installed OpenAI / Azure OpenAI SDK</span>\n' +
      'ashline.<span class="syn-fn">instrument</span>(app_id=<span class="syn-str">"maf-service"</span>, env=<span class="syn-str">"prod"</span>)\n\n' +
      '<span class="syn-kw">async with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"triage-agent"</span>, session_id=<span class="syn-str">"thread_42"</span>):\n' +
      '    result = <span class="syn-kw">await</span> agent.<span class="syn-fn">run</span>(<span class="syn-str">"Route this customer ticket."</span>)',
    anthropic:
      '<span class="syn-kw">from</span> anthropic <span class="syn-kw">import</span> Anthropic\n' +
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Automatically normalizes input, cache_read &amp; cache_write tokens</span>\n' +
      'client = ashline.<span class="syn-fn">wrap</span>(Anthropic(), app_id=<span class="syn-str">"support-bot"</span>)\n\n' +
      '<span class="syn-cm"># Supports messages.create (sync/async, streaming) &amp; messages.stream</span>\n' +
      '<span class="syn-kw">with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"doc-summary"</span>, team=<span class="syn-str">"knowledge"</span>):\n' +
      '    client.messages.<span class="syn-fn">create</span>(\n' +
      '        model=<span class="syn-str">"claude-sonnet-4-5"</span>, max_tokens=<span class="syn-num">512</span>, messages=[...]\n' +
      '    )',
    gemini:
      '<span class="syn-kw">from</span> google <span class="syn-kw">import</span> genai\n' +
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Includes thoughts_token_count in output &amp; preserves cached tokens</span>\n' +
      'client = ashline.<span class="syn-fn">wrap</span>(genai.<span class="syn-fn">Client</span>(), app_id=<span class="syn-str">"support-bot"</span>)\n\n' +
      '<span class="syn-cm"># Supports sync models.* and async aio.models.* (streaming included)</span>\n' +
      '<span class="syn-kw">with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"gemini-summary"</span>, session_id=<span class="syn-str">"sess_456"</span>):\n' +
      '    client.models.<span class="syn-fn">generate_content</span>(\n' +
      '        model=<span class="syn-str">"gemini-2.5-flash"</span>, contents=<span class="syn-str">"Summarize this policy."</span>\n' +
      '    )',
    mistral:
      '<span class="syn-kw">from</span> mistralai <span class="syn-kw">import</span> Mistral\n' +
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Unwraps CompletionEvent.data chunks &amp; tracks cached prompt tokens</span>\n' +
      'client = ashline.<span class="syn-fn">wrap</span>(Mistral(api_key=<span class="syn-str">"..."</span>), app_id=<span class="syn-str">"support-bot"</span>)\n\n' +
      '<span class="syn-cm"># Supports chat.complete / stream &amp; complete_async / stream_async</span>\n' +
      '<span class="syn-kw">with</span> ashline.<span class="syn-fn">context</span>(feature=<span class="syn-str">"fast-triage"</span>, session_id=<span class="syn-str">"sess_789"</span>):\n' +
      '    client.chat.<span class="syn-fn">complete</span>(\n' +
      '        model=<span class="syn-str">"mistral-5-nano"</span>, messages=[...]\n' +
      '    )'
  };

  var activeTab = "feature";
  var activeSdk = "openai";
  var cmdEl = document.getElementById("cmdText");
  var outEl = document.getElementById("termOutput");
  var sdkEl = document.getElementById("code-step2");
  var typeTimer = null;

  var PROD_DATA = {
    k8s:
      '<span class="syn-cm"># 1. App env — emits metadata-only JSON tagged with "ashline":"event.v1"</span>\n' +
      'ASHLINE_EXPORTER=stdout\n\n' +
      '<span class="syn-cm"># 2. Quick check across live pods via kubectl (grep optional; CLI also ignores app logs)</span>\n' +
      'kubectl logs -l app=support-bot --since=24h --max-log-requests=20 \\\n' +
      '  | grep -F <span class="syn-str">\'"ashline":"event.v1"\'</span> \\\n' +
      '  | ashline analyze - --by app_id,feature',
    lambda:
      '<span class="syn-cm"># 1. App env (flushes synchronously before return — immune to Lambda freeze)</span>\n' +
      'ASHLINE_EXPORTER=stdout\n\n' +
      '<span class="syn-cm"># 2. CloudWatch Logs subscription filter → Kinesis Firehose → S3 (.gz)</span>\n' +
      '<span class="syn-cm">#    Filter pattern: { $.ashline = "event.v1" }</span>\n\n' +
      '<span class="syn-cm"># 3. Sync &amp; analyze (auto-unwraps Firehose &amp; DATA_MESSAGE batches)</span>\n' +
      'aws s3 sync s3://your-org-logs/ashline-lambda/ ./lambda-logs/\n' +
      'ashline analyze ./lambda-logs/ --since 30d --by app_id,feature',
    cloudrun:
      '<span class="syn-cm"># 1. App env</span>\n' +
      'ASHLINE_EXPORTER=stdout\n\n' +
      '<span class="syn-cm"># 2. Dedicated Cloud Logging sink → Cloud Storage</span>\n' +
      'gcloud logging sinks create ashline-events storage.googleapis.com/your-bucket \\\n' +
      '  --log-filter=<span class="syn-str">\'jsonPayload.ashline="event.v1"\'</span>\n\n' +
      '<span class="syn-cm"># 3. Sync &amp; analyze locally (handles jsonPayload &amp; textPayload)</span>\n' +
      'gcloud storage rsync -r gs://your-bucket/ ./gcp-logs/\n' +
      'ashline analyze ./gcp-logs/ --since 30d --by app_id,env,feature',
    azure:
      '<span class="syn-cm"># 1. App Service application settings (zero deps, atomic sync flush)</span>\n' +
      'ASHLINE_EXPORTER=stdout\n\n' +
      '<span class="syn-cm"># 2. Filter server-side in Log Analytics (KQL) &amp; pipe directly to CLI</span>\n' +
      'az monitor log-analytics query -w &lt;workspace-id&gt; --timespan P30D \\\n' +
      '  --analytics-query <span class="syn-str">\'AppServiceConsoleLogs | where ResultDescription contains "\\"ashline\\":\\"event.v1\\"" | project ResultDescription\'</span> \\\n' +
      '  -o tsv | ashline analyze - --by app_id,feature',
    otel:
      '<span class="syn-cm"># 1. Reuse your existing OpenTelemetry TracerProvider (zero mandatory deps)</span>\n' +
      'pip install <span class="syn-str">"ashline[otel]"</span>\n' +
      'ASHLINE_EXPORTER=otel   <span class="syn-cm"># emits scope.name="ashline", ashline.marker="event.v1"</span>\n\n' +
      '<span class="syn-cm"># 2. OTel Collector: keep only Ashline spans &amp; write OTLP JSON locally (no S3)</span>\n' +
      'processors:\n' +
      '  filter/ashline:\n' +
      '    error_mode: ignore\n' +
      '    traces:\n' +
      '      span:\n' +
      '        - <span class="syn-str">\'instrumentation_scope.name != "ashline" and attributes["ashline.marker"] != "event.v1"\'</span>\n' +
      'exporters:\n' +
      '  file/ashline:\n' +
      '    path: /var/log/otel/ashline.json\n\n' +
      '<span class="syn-cm"># 3. Analyze the exported OTLP JSON &amp; export FOCUS 1.5 CSV</span>\n' +
      'ashline analyze /var/log/otel/ --since 30d --format focus &gt; costs.focus.csv\n\n' +
      '<span class="syn-cm"># Zero-SDK alternative: scan existing standard gen_ai.* OTLP exports directly</span>\n' +
      'ashline analyze ./otel-traces.json.gz --otel-genai --otel-feature-attr app.feature --by feature,model',
    hook:
      '<span class="syn-kw">from</span> openai <span class="syn-kw">import</span> OpenAI\n' +
      '<span class="syn-kw">import</span> ashline\n\n' +
      '<span class="syn-cm"># Forward events to Kafka, ClickHouse, Datadog, or any internal bus (fail-open)</span>\n' +
      'client = ashline.<span class="syn-fn">wrap</span>(\n' +
      '    OpenAI(),\n' +
      '    app_id=<span class="syn-str">"support-bot"</span>,\n' +
      '    exporter=<span class="syn-kw">lambda</span> ev: my_queue.<span class="syn-fn">publish</span>(ev),  <span class="syn-cm"># or any object with .emit(ev)</span>\n' +
      ')'
  };

  var activeProd = "k8s";
  var prodEl = document.getElementById("code-prod");

  function prefersReducedMotion() {
    return window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  }

  function renderTerminal(key, animate) {
    activeTab = key;
    var data = TERM_DATA[key];
    if (!data) return;
    if (typeTimer) { clearInterval(typeTimer); typeTimer = null; }

    if (!animate || prefersReducedMotion()) {
      cmdEl.textContent = data.cmd;
      outEl.innerHTML = data.html;
      outEl.classList.remove("dimming");
      return;
    }

    outEl.classList.add("dimming");
    cmdEl.textContent = "";
    var i = 0;
    typeTimer = setInterval(function () {
      i += 2;
      cmdEl.textContent = data.cmd.slice(0, i);
      if (i >= data.cmd.length) {
        clearInterval(typeTimer);
        typeTimer = null;
        outEl.innerHTML = data.html;
        requestAnimationFrame(function () {
          outEl.classList.remove("dimming");
        });
      }
    }, 16);
  }

  function flashCopied(btn) {
    var prev = btn.textContent;
    btn.textContent = "Copied!";
    btn.classList.add("copied");
    setTimeout(function () {
      btn.textContent = prev;
      btn.classList.remove("copied");
    }, 1400);
  }

  function copyText(text, btn) {
    if (!navigator.clipboard) return;
    navigator.clipboard.writeText(text).then(function () {
      flashCopied(btn);
    });
  }

  // Hero install toggle (CLI / Python SDK)
  var heroInstallEl = document.getElementById("heroInstall");
  document.querySelectorAll("[data-install]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      document.querySelectorAll("[data-install]").forEach(function (b) {
        b.classList.remove("active");
        b.setAttribute("aria-selected", "false");
      });
      btn.classList.add("active");
      btn.setAttribute("aria-selected", "true");
      activeInstall = btn.getAttribute("data-install");
      heroInstallEl.textContent = INSTALL_CMDS[activeInstall];
    });
  });

  document.getElementById("heroCopyBtn").addEventListener("click", function (e) {
    copyText(INSTALL_CMDS[activeInstall], e.currentTarget);
  });

  // Terminal tabs
  document.querySelectorAll("[data-tab]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      document.querySelectorAll("[data-tab]").forEach(function (b) {
        b.classList.remove("active");
        b.setAttribute("aria-selected", "false");
      });
      btn.classList.add("active");
      btn.setAttribute("aria-selected", "true");
      renderTerminal(btn.getAttribute("data-tab"), true);
    });
  });

  document.getElementById("replayBtn").addEventListener("click", function () {
    renderTerminal(activeTab, true);
  });

  document.getElementById("copyCmdBtn").addEventListener("click", function (e) {
    copyText(TERM_DATA[activeTab].cmd, e.currentTarget);
  });

  // SDK tabs
  function renderSdk(key) {
    activeSdk = key;
    sdkEl.innerHTML = SDK_DATA[key];
  }
  document.querySelectorAll("[data-sdk]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      document.querySelectorAll("[data-sdk]").forEach(function (b) {
        b.classList.remove("active");
      });
      btn.classList.add("active");
      renderSdk(btn.getAttribute("data-sdk"));
    });
  });

  document.getElementById("copySdkBtn").addEventListener("click", function (e) {
    copyText(sdkEl.textContent, e.currentTarget);
  });

  // Production pipeline tabs
  function renderProd(key) {
    activeProd = key;
    if (prodEl && PROD_DATA[key]) prodEl.innerHTML = PROD_DATA[key];
  }
  document.querySelectorAll("[data-prod]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      document.querySelectorAll("[data-prod]").forEach(function (b) {
        b.classList.remove("active");
      });
      btn.classList.add("active");
      renderProd(btn.getAttribute("data-prod"));
    });
  });

  document.getElementById("copyProdBtn").addEventListener("click", function (e) {
    copyText(prodEl.textContent, e.currentTarget);
  });

  // Generic copy buttons
  document.querySelectorAll("[data-copy-text]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      copyText(btn.getAttribute("data-copy-text"), btn);
    });
  });
  document.querySelectorAll("[data-copy-el]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var target = document.getElementById(btn.getAttribute("data-copy-el"));
      if (target) copyText(target.textContent, btn);
    });
  });

  // Bento card pointer spotlight
  document.querySelectorAll(".bento-card").forEach(function (card) {
    card.addEventListener("pointermove", function (e) {
      var rect = card.getBoundingClientRect();
      card.style.setProperty("--mx", (e.clientX - rect.left) + "px");
      card.style.setProperty("--my", (e.clientY - rect.top) + "px");
    });
  });

  // Scroll reveal
  var reveals = document.querySelectorAll(".reveal");
  if ("IntersectionObserver" in window && !prefersReducedMotion()) {
    var io = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (entry.isIntersecting) {
          entry.target.classList.add("in");
          io.unobserve(entry.target);
        }
      });
    }, { threshold: 0.12 });
    reveals.forEach(function (el) { io.observe(el); });
  } else {
    reveals.forEach(function (el) { el.classList.add("in"); });
  }

  // Initial render
  renderTerminal("feature", false);
  renderSdk(activeSdk);
  renderProd(activeProd);
})();
