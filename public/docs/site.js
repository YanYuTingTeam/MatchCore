// Enhancements only: HTML, links, requests and responses remain usable without JS.
(() => {
  'use strict';
  const q = (s, el = document) => el.querySelector(s);
  const all = (s, el = document) => [...el.querySelectorAll(s)];
  const root = document.documentElement;
  root.classList.add('js');
  const remember = (op, ...args) => { try { return localStorage[op](...args); } catch { return null; } };
  const theme = q('#theme');
  function applyTheme(value) {
    root.dataset.theme = value;
    theme.setAttribute('aria-label', value === 'dark' ? '切换为浅色' : '切换为深色');
    theme.title = theme.getAttribute('aria-label');
  }
  applyTheme(remember('getItem', 'matchcore-docs-theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'));
  theme.addEventListener('click', () => { applyTheme(root.dataset.theme === 'dark' ? 'light' : 'dark'); remember('setItem','matchcore-docs-theme',root.dataset.theme); });

  const rail = q('#site-nav'), menu = q('.mobile-menu');
  function closeMenu() { rail.classList.remove('is-open'); menu.setAttribute('aria-expanded','false'); }
  menu.setAttribute('aria-controls','site-nav'); menu.setAttribute('aria-expanded','false');
  menu.addEventListener('click', ev => { ev.preventDefault(); rail.classList.toggle('is-open'); menu.setAttribute('aria-expanded',rail.classList.contains('is-open')); if (rail.classList.contains('is-open')) q('.mobile-head a',rail).focus(); });
  q('.mobile-head a').addEventListener('click', ev => { ev.preventDefault(); closeMenu(); menu.focus(); });
  document.addEventListener('keydown', ev => { if (ev.key === 'Escape' && rail.classList.contains('is-open')) {closeMenu(); menu.focus();} });
  const current = q('[aria-current="page"]',rail);
  if (current && !matchMedia('(max-width:760px)').matches) { const box=current.getBoundingClientRect(), frame=rail.getBoundingClientRect(); if(box.bottom>frame.bottom-20) rail.scrollTop=box.top-frame.top-frame.height*.48; }

  const links = all('.nav-group a',rail).map(a => ({url:a.getAttribute('href'),title:a.dataset.title,path:a.dataset.path,group:q('summary',a.closest('details')).textContent, keywords:a.dataset.search||''}));
  const dialog=q('#search-panel'), input=q('#search-input'), results=q('#search-results'), count=q('#search-count'), opener=q('#open-search');
  function search() {
    const words=input.value.toLowerCase().trim().split(/\s+/).filter(Boolean);
    const score = d => { const t=d.title.toLowerCase(), p=(d.path||d.url).toLowerCase(), all=[t,p,d.keywords,d.group].join(' ').toLowerCase(); if(words.some(w=>!all.includes(w)))return -1; return words.reduce((s,w)=>s+(p.endsWith('/'+w)||p===w?10:t.includes(w)?5:p.includes(w)?3:1),0); };
    const found=links.map(d=>({d,s:score(d)})).filter(x=>x.s>=0).sort((a,b)=>b.s-a.s);
    const rows=words.length?found:found.slice(0,7);results.replaceChildren();
    for(const {d} of rows){const li=document.createElement('li'),a=document.createElement('a'),small=document.createElement('small');a.href=d.url;a.textContent=d.title;small.textContent=d.path || d.group;a.append(small);li.append(a);results.append(li);}
    count.textContent = !words.length ? '常用入口 · 支持路径、参数与关键词' : found.length ? `找到 ${found.length} 页` : '没有匹配页面，试试 join、sessionid 或 心跳。';
  }
  function openSearch(ev){if(typeof dialog.showModal!=='function')return;ev?.preventDefault();if(dialog.open)return;closeMenu();dialog.showModal();input.value='';search();input.focus();}
  opener.addEventListener('click',openSearch);q('#close-search').addEventListener('click',()=>dialog.close());dialog.addEventListener('close',()=>opener.focus());dialog.addEventListener('click',ev=>{if(ev.target===dialog){const r=dialog.getBoundingClientRect();if(ev.clientX<r.left||ev.clientX>r.right||ev.clientY<r.top||ev.clientY>r.bottom)dialog.close();}});
  document.addEventListener('keydown',ev=>{if(dialog.open||ev.isComposing)return;if((ev.key==='/'&&!['INPUT','TEXTAREA'].includes(ev.target.tagName))||((ev.ctrlKey||ev.metaKey)&&ev.key.toLowerCase()==='k'))openSearch(ev);});
  input.addEventListener('input',search);dialog.addEventListener('keydown',ev=>{const items=all('a',results);if(!items.length||ev.isComposing)return;let i=items.indexOf(document.activeElement);if(ev.key==='ArrowDown'||ev.key==='ArrowUp'){ev.preventDefault();i=ev.key==='ArrowDown'?(i+1)%items.length:i<=0?items.length-1:i-1;items[i].focus();}else if(ev.key==='Enter'&&document.activeElement===input){ev.preventDefault();items[0].click();}});

  const localNav=q('.local-outline');
  if(localNav){localNav.addEventListener('click',ev=>{if(ev.target.closest('a'))localNav.open=false;});}

  const samples=q('.request-samples');
  if(samples){
    const figures=all('figure',samples), family=fig=>{const lang=q('figcaption small',fig)?.textContent||'';return lang.includes('PowerShell')?'powershell':lang.includes('Bash')?'bash':'';};
    const families=['bash','powershell'].filter(k=>figures.some(f=>family(f)===k));
    if(families.length>1){
      const tabs=document.createElement('div');tabs.className='sample-switch';tabs.setAttribute('role','group');tabs.setAttribute('aria-label','示例命令环境');samples.prepend(tabs);
      const buttons=families.map(k=>{const b=document.createElement('button');b.type='button';b.textContent=k==='bash'?'Bash':'PowerShell';tabs.append(b);b.addEventListener('click',()=>show(k));return b;});
      function show(k){figures.forEach(f=>{f.hidden=!!family(f)&&family(f)!==k;});buttons.forEach((b,i)=>b.setAttribute('aria-pressed',String(k===families[i])));remember('setItem','matchcore-docs-shell',k);}
      show(remember('getItem','matchcore-docs-shell')==='powershell'?'powershell':'bash');
    }
  }
  for(const figure of all('figure.sample')){
    if(!q('figcaption small',figure)?.textContent.startsWith('JSON'))continue;
    const code=q('pre code',figure), raw=code.textContent, rx=/("(?:\\.|[^"\\])*")(\s*:)?|\b(?:true|false|null|\d+)\b/g; let from=0;const frag=document.createDocumentFragment();
    for(const token of raw.matchAll(rx)){frag.append(raw.slice(from,token.index));const span=document.createElement('span');span.className=token[2]?'jkey':token[1]?'jstr':'jval';span.textContent=token[0];frag.append(span);from=token.index+token[0].length;}frag.append(raw.slice(from));code.replaceChildren(frag);
  }
  for(const pre of all('figure pre')) { const cap=pre.closest('figure').querySelector('figcaption');if(!cap)continue;const btn=document.createElement('button');btn.type='button';btn.className='copy';btn.textContent='复制';btn.setAttribute('aria-label','复制这段示例');cap.append(btn);
    btn.addEventListener('click',async()=>{try{if(!navigator.clipboard) throw new Error('no clipboard');await navigator.clipboard.writeText(pre.textContent);btn.textContent='已复制';}catch{const range=document.createRange();range.selectNodeContents(pre);const sel=window.getSelection();sel.removeAllRanges();sel.addRange(range);btn.textContent='已选中，请复制';}setTimeout(()=>btn.textContent='复制',1800);}); }
  const headings=all('article h2[id]'), outlines=all('.outline a:not(.up)'); let queued=false;
  function mark(){let active=headings[0];for(const h of headings){if(h.getBoundingClientRect().top>110)break;active=h;}for(const a of outlines){if(active&&a.hash==='#'+active.id)a.setAttribute('aria-current','location');else a.removeAttribute('aria-current');}queued=false;}
  if(outlines.length){document.addEventListener('scroll',()=>{if(!queued){queued=true;requestAnimationFrame(mark);}}, {passive:true});mark();}
})();
