export default { title: 'Design language/Foundations' };

const colors = [
  ['Primary', '--ds-primary'], ['Accent', '--ds-accent'], ['Canvas', '--ds-canvas'],
  ['Surface', '--ds-surface'], ['Border', '--ds-border'], ['Text', '--ds-text'],
  ['Muted text', '--ds-text-subtle'], ['Focus', '--ds-focus'],
];

export const Color = {
  render: () => `<section aria-label="ZZIRA color tokens" style="display:grid;grid-template-columns:repeat(auto-fit,minmax(140px,1fr));gap:16px">
    ${colors.map(([name, token]) => `<article class="surface-card" style="margin:0">
      <div aria-hidden="true" style="min-height:56px;background:var(${token});border:1px solid var(--ds-border);border-radius:var(--ds-radius)"></div>
      <h2 style="margin:9px 0 2px;font-size:16px">${name}</h2><code>${token}</code>
    </article>`).join('')}
  </section>`,
};

export const Typography = {
  render: () => `<section class="surface-card">
    <header class="page-header"><div><span class="eyebrow">Payments</span><h1>Release readiness</h1><p>Review the changes included in the next release.</p></div></header>
    <h2>Work in progress</h2><p>The team is updating the payments API and preparing a support runbook.</p>
    <small class="muted">Last updated yesterday</small><p><code style="font-family:var(--utility-font)">PAY-142</code></p>
  </section>`,
};
