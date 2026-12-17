import { scenes } from './scenes.mjs';

const select = document.querySelector('#tour-scene');
const frame = document.querySelector('#workspace');
const hint = document.querySelector('#tour-hint');
const previous = document.querySelector('#previous');
const next = document.querySelector('#next');
const reset = document.querySelector('#reset');
const hasWork = scene => Boolean(scene.project) || scene.id === 'types';
let current;

for (const scene of scenes) select.add(new Option(scene.label, scene.id));

function selectScene(index) {
  current = index;
  const scene = scenes[index];
  select.value = scene.id;
  frame.title = `ZZIRA demo · ${scene.label}`;
  hint.textContent = scene.instruction;
  previous.disabled = index === 0;
  next.disabled = index === scenes.length - 1;
  reset.title = hasWork(scene) ? 'Reset issues, boards, and work types' : 'Reset the current step';
  if (location.hash !== `#${scene.id}`) history.replaceState(null, '', `#${scene.id}`);
}

function show(index) {
  selectScene(index);
  frame.src = `./${scenes[index].id}.html`;
}

function readHash() {
  const found = scenes.findIndex(scene => `#${scene.id}` === location.hash);
  show(Math.max(0, found));
}
select.addEventListener('change', () => show(select.selectedIndex));
previous.addEventListener('click', () => show(current - 1));
next.addEventListener('click', () => show(current + 1));
reset.addEventListener('click', () => {
  if (hasWork(scenes[current])) frame.contentWindow.zziraDemoWork?.reset();
  show(current);
});
window.addEventListener('hashchange', readHash);
// Keep the guide in step with navigation inside the real workspace sidebar.
frame.addEventListener('load', () => {
  const name = frame.contentWindow.location.pathname.split('/').pop()?.replace(/\.html$/, '');
  const index = scenes.findIndex(scene => scene.id === name);
  if (index >= 0 && current !== index) selectScene(index);
});
readHash();
