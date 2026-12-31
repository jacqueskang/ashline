(function () {
  var demoCommand = "curl -fsSL https://raw.githubusercontent.com/jacqueskang/ashline/main/examples/demo-otlp.jsonl | ashline analyze - --offline";

  var TERM_DATA = {
    service: {
      cmd: demoCommand,
      html: [
        "<span class=\"c-dim\">Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z</span>",
        "<span class=\"c-dim\">Source: stdin  |  Grouped by: app_id,model  |  Currency: USD</span>",
        "<span class=\"c-dim\">Intel: 2026-12-30 (embedded)</span>",
        "",
        "APP_ID          MODEL                        PROVIDER     CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE",
        "<span class=\"c-dim\">----------------------------------------------------------------------------------------------------------------</span>",
        "legal-copilot   claude-opus-4-1-20250805     anthropic      145   16.98M / 896.34K      61%     $189.69    73.2%",
        "support-bot     claude-3-5-sonnet-20241022   anthropic      105   18.37M / 887.69K      66%      $36.66    14.1%",
        "support-bot     gpt-4o-2024-08-06            openai         126    11.09M / 13.93K       1%      $27.72    10.7%",
        "legal-copilot   claude-sonnet-4-5-20250929   anthropic       13     1.19M / 50.02K      29%       $3.39     1.3%",
        "support-bot     openai/gpt-4o                openrouter       9   405.75K / 11.86K       0%       $1.13     0.4%",
        "support-bot     gpt-4.1-mini-2025-04-14      openai          56     2.85M / 74.80K      69%       $0.67     0.3%",
        "<span class=\"c-dim\">----------------------------------------------------------------------------------------------------------------</span>",
        "<span class=\"c-bold\">TOTAL                                                       454     50.89M / 1.93M      49%     $259.26   100.0%</span>",
        "",
        "Summary",
        "  Calls: 454 (errors: 11, timeouts: 0)",
        "",
        "<span class=\"c-green\">Tier 1 recommendations (safe quick wins)</span>",
        "APP_ID          MODEL                        PROVIDER     ACTION                                                                EST. SAVINGS",
        "<span class=\"c-dim\">--------------------------------------------------------------------------------------------------------------------------------------------</span>",
        "legal-copilot   claude-opus-4-1-20250805     anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-opus-4-1-20250805 → claude-opus-5-6       -$141.16 (-54.4%)",
        "support-bot     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH105]</span> Consider Batch API                                        -$13.86 (-5.3%)",
        "support-bot     claude-3-5-sonnet-20241022   anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-3-5-sonnet-20241022 → claude-sonnet-5-6     -$13.44 (-5.2%)",
        "support-bot     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH103]</span> Enable prompt caching                                      -$6.79 (-2.6%)",
        "support-bot     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH101]</span> Switch gpt-4o-2024-08-06 → gpt-4.1                         -$5.60 (-2.2%)",
        "legal-copilot   claude-sonnet-4-5-20250929   anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-sonnet-4-5-20250929 → claude-sonnet-5-6      -$1.17 (-0.4%)",
        "support-bot     gpt-4.1-mini-2025-04-14      openai       <span class=\"c-green\">[ASH105]</span> Consider Batch API                                         -$0.34 (-0.1%)",
        "support-bot     openai/gpt-4o                openrouter   <span class=\"c-green\">[ASH101]</span> Switch openai/gpt-4o → openrouter/gpt-4.1                  -$0.23 (-0.1%)",
        "support-bot     gpt-4.1-mini-2025-04-14      openai       <span class=\"c-green\">[ASH102]</span> Migrate deprecated model gpt-4.1-mini-2025-04-14               Deprecated",
        "support-bot     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH107]</span> Investigate excessive retries or failures                     Reliability",
        "",
        "<span class=\"c-amber\">Tier 2 recommendations (verify quality first)</span>",
        "APP_ID          MODEL                        PROVIDER     ACTION                                                                 EST. SAVINGS",
        "<span class=\"c-dim\">---------------------------------------------------------------------------------------------------------------------------------------------</span>",
        "legal-copilot   claude-opus-4-1-20250805     anthropic    <span class=\"c-amber\">[ASH201]</span> Downgrade claude-opus-4-1-20250805 → claude-sonnet-5-6   -$165.42 (-63.8%)",
        "support-bot     gpt-4o-2024-08-06            openai       <span class=\"c-amber\">[ASH201]</span> Downgrade gpt-4o-2024-08-06 → gpt-5.4-mini                 -$19.42 (-7.5%)",
        "",
        "<span class=\"c-dim\">Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules</span>",
      ].join("\n"),
    },
    agent: {
      cmd: demoCommand + " --by agent,model",
      html: [
        "<span class=\"c-dim\">Ashline Cost Attribution  |  2026-12-17 02:05Z .. 2026-12-23 21:57Z</span>",
        "<span class=\"c-dim\">Source: stdin  |  Grouped by: agent,model  |  Currency: USD</span>",
        "<span class=\"c-dim\">Intel: 2026-12-30 (embedded)</span>",
        "",
        "AGENT             MODEL                        PROVIDER     CALLS    TOKENS (IN/OUT)   CACHED   EST. COST    SHARE",
        "<span class=\"c-dim\">------------------------------------------------------------------------------------------------------------------</span>",
        "contract-review   claude-opus-4-1-20250805     anthropic      136   15.83M / 840.40K      63%     $172.60    66.6%",
        "doc-summary       claude-3-5-sonnet-20241022   anthropic      105   18.37M / 887.69K      66%      $36.66    14.1%",
        "refund-triage     gpt-4o-2024-08-06            openai         126    11.09M / 13.93K       1%      $27.72    10.7%",
        "(unnamed)         claude-opus-4-1-20250805     anthropic        9     1.15M / 55.93K      28%      $17.08     6.6%",
        "(unnamed)         claude-sonnet-4-5-20250929   anthropic       13     1.19M / 50.02K      29%       $3.39     1.3%",
        "(unnamed)         openai/gpt-4o                openrouter       9   405.75K / 11.86K       0%       $1.13     0.4%",
        "rag-search        gpt-4.1-mini-2025-04-14      openai          56     2.85M / 74.80K      69%       $0.67     0.3%",
        "<span class=\"c-dim\">------------------------------------------------------------------------------------------------------------------</span>",
        "<span class=\"c-bold\">TOTAL                                                         454     50.89M / 1.93M      49%     $259.26   100.0%</span>",
        "",
        "Summary",
        "  Calls: 454 (errors: 11, timeouts: 0)",
        "",
        "<span class=\"c-green\">Tier 1 recommendations (safe quick wins)</span>",
        "AGENT             MODEL                        PROVIDER     ACTION                                                                EST. SAVINGS",
        "<span class=\"c-dim\">----------------------------------------------------------------------------------------------------------------------------------------------</span>",
        "contract-review   claude-opus-4-1-20250805     anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-opus-4-1-20250805 → claude-opus-5-6       -$128.57 (-49.6%)",
        "refund-triage     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH105]</span> Consider Batch API                                        -$13.86 (-5.3%)",
        "doc-summary       claude-3-5-sonnet-20241022   anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-3-5-sonnet-20241022 → claude-sonnet-5-6     -$13.44 (-5.2%)",
        "(unnamed)         claude-opus-4-1-20250805     anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-opus-4-1-20250805 → claude-opus-5-6         -$12.59 (-4.9%)",
        "refund-triage     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH103]</span> Enable prompt caching                                      -$6.79 (-2.6%)",
        "refund-triage     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH101]</span> Switch gpt-4o-2024-08-06 → gpt-4.1                         -$5.60 (-2.2%)",
        "(unnamed)         claude-sonnet-4-5-20250929   anthropic    <span class=\"c-green\">[ASH101]</span> Switch claude-sonnet-4-5-20250929 → claude-sonnet-5-6      -$1.17 (-0.4%)",
        "rag-search        gpt-4.1-mini-2025-04-14      openai       <span class=\"c-green\">[ASH105]</span> Consider Batch API                                         -$0.34 (-0.1%)",
        "(unnamed)         openai/gpt-4o                openrouter   <span class=\"c-green\">[ASH101]</span> Switch openai/gpt-4o → openrouter/gpt-4.1                  -$0.23 (-0.1%)",
        "rag-search        gpt-4.1-mini-2025-04-14      openai       <span class=\"c-green\">[ASH102]</span> Migrate deprecated model gpt-4.1-mini-2025-04-14               Deprecated",
        "refund-triage     gpt-4o-2024-08-06            openai       <span class=\"c-green\">[ASH107]</span> Investigate excessive retries or failures                     Reliability",
        "",
        "<span class=\"c-amber\">Tier 2 recommendations (verify quality first)</span>",
        "AGENT             MODEL                        PROVIDER     ACTION                                                                 EST. SAVINGS",
        "<span class=\"c-dim\">-----------------------------------------------------------------------------------------------------------------------------------------------</span>",
        "contract-review   claude-opus-4-1-20250805     anthropic    <span class=\"c-amber\">[ASH201]</span> Downgrade claude-opus-4-1-20250805 → claude-sonnet-5-6   -$150.58 (-58.1%)",
        "refund-triage     gpt-4o-2024-08-06            openai       <span class=\"c-amber\">[ASH201]</span> Downgrade gpt-4o-2024-08-06 → gpt-5.4-mini                 -$19.42 (-7.5%)",
        "",
        "<span class=\"c-dim\">Tip: use --format json for full details · --ignore ASH105,ASH201 to hide rules</span>",
      ].join("\n"),
    },
    focus: {
      cmd: demoCommand + " --format focus",
      html: [
        "ChargePeriodStart,ChargePeriodEnd,ServiceProviderName,ServiceCategory,ServiceName,ChargeCategory,SkuId,ResourceName,BillingCurrency,BilledCost,EffectiveCost,ConsumedQuantity,ConsumedUnit,Tags,x_AshlineCostBasis,x_AshlineCalls,x_AshlineTokensIn,x_AshlineTokensOut,x_AshlineTokensCached",
        "2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,anthropic,AI and Machine Learning,LLM API,Usage,anthropic:claude-3-5-sonnet-20241022,support-bot,USD,,5.305743,2822583,Tokens,&quot;{&quot;&quot;app_id&quot;&quot;:&quot;&quot;support-bot&quot;&quot;,&quot;&quot;agent&quot;&quot;:&quot;&quot;doc-summary&quot;&quot;}&quot;,estimated,15,2696854,125729,1790108",
        "2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,anthropic,AI and Machine Learning,LLM API,Usage,anthropic:claude-opus-4-1-20250805,legal-copilot,USD,,28.526963,2778443,Tokens,&quot;{&quot;&quot;app_id&quot;&quot;:&quot;&quot;legal-copilot&quot;&quot;,&quot;&quot;agent&quot;&quot;:&quot;&quot;contract-review&quot;&quot;}&quot;,estimated,22,2638474,139969,1678653",
        "2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,anthropic,AI and Machine Learning,LLM API,Usage,anthropic:claude-opus-4-1-20250805,legal-copilot,USD,,3.901911,270997,Tokens,&quot;{&quot;&quot;app_id&quot;&quot;:&quot;&quot;legal-copilot&quot;&quot;}&quot;,estimated,2,258544,12453,67424",
        "2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,anthropic,AI and Machine Learning,LLM API,Usage,anthropic:claude-sonnet-4-5-20250929,legal-copilot,USD,,0.548553,204162,Tokens,&quot;{&quot;&quot;app_id&quot;&quot;:&quot;&quot;legal-copilot&quot;&quot;}&quot;,estimated,2,196667,7495,56990",
        "2026-12-17T00:00:00Z,2026-12-18T00:00:00Z,openai,AI and Machine Learning,LLM API,Usage,openai:gpt-4.1-mini-2025-04-14,support-bot,USD,,0.103977,442835,Tokens,&quot;{&quot;&quot;app_id&quot;&quot;:&quot;&quot;support-bot&quot;&quot;,&quot;&quot;agent&quot;&quot;:&quot;&quot;rag-search&quot;&quot;}&quot;,estimated,8,431099,11736,290800",
        "",
        "<span class=\"c-dim\">First five daily rollup rows shown.</span>",
      ].join("\n"),
    },
    json: {
      cmd: demoCommand + " --format json",
      html: [
        "{",
        "  &quot;source&quot;: &quot;stdin&quot;,",
        "  &quot;grouped_by&quot;: &quot;app_id,model&quot;,",
        "  &quot;currency&quot;: &quot;USD&quot;,",
        "  &quot;totals&quot;: {",
        "    &quot;calls&quot;: 454,",
        "    &quot;tokens_in&quot;: 50888111,",
        "    &quot;tokens_out&quot;: 1934627,",
        "    &quot;tokens_cached&quot;: 24897725,",
        "    &quot;cached_pct&quot;: 48.92640837070961,",
        "    &quot;est_cost_usd&quot;: 259.26349244999983,",
        "    &quot;priced_calls&quot;: 454,",
        "    &quot;unpriced_calls&quot;: 0,",
        "    &quot;errors&quot;: 11,",
        "    &quot;timeouts&quot;: 0,",
        "    &quot;cancelled&quot;: 0",
        "  },",
        "  &quot;rows&quot;: [",
        "    {",
        "      &quot;model&quot;: &quot;claude-opus-4-1-20250805&quot;,",
        "      &quot;provider&quot;: &quot;anthropic&quot;,",
        "      &quot;app_id&quot;: &quot;legal-copilot&quot;,",
        "      &quot;calls&quot;: 145,",
        "      &quot;tokens_in&quot;: 16984238,",
        "      &quot;tokens_out&quot;: 896336,",
        "      &quot;tokens_cached&quot;: 10279731,",
        "      &quot;cached_pct&quot;: 60.52512335260493,",
        "      &quot;est_cost_usd&quot;: 189.68726399999997,",
        "      &quot;share_pct&quot;: 73.16389292124576,",
        "      &quot;priced&quot;: true,",
        "      &quot;unpriced_calls&quot;: 0",
        "    },",
        "    {",
        "      &quot;model&quot;: &quot;claude-3-5-sonnet-20241022&quot;,",
        "      &quot;provider&quot;: &quot;anthropic&quot;,",
        "      &quot;app_id&quot;: &quot;support-bot&quot;,",
        "      &quot;calls&quot;: 105,",
        "      &quot;tokens_in&quot;: 18369889,",
        "      &quot;tokens_out&quot;: 887689,",
        "      &quot;tokens_cached&quot;: 12197020,",
        "      &quot;cached_pct&quot;: 66.39680838572296,",
        "      &quot;est_cost_usd&quot;: 36.65841525000002,",
        "      &quot;share_pct&quot;: 14.13944358443361,",
        "      &quot;priced&quot;: true,",
        "      &quot;unpriced_calls&quot;: 0",
        "    }",
        "  ]",
        "}",
        "",
        "<span class=\"c-dim\">Report excerpt, first two rows shown.</span>",
      ].join("\n"),
    },
  };

  var activeTab = "service";
  var cmdEl = document.getElementById("cmdText");
  var outEl = document.getElementById("termOutput");
  var typeTimer = null;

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
  renderTerminal(activeTab, false);
})();
