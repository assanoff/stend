const fs=require('fs');
const html=fs.readFileSync(process.argv[2],'utf8');
// --- parse table rows from the generated html ---
const rowRe=/<tr class="(pkg|file)" data-path="([^"]+)" data-stmts="(\d+)" data-missed="(\d+)" data-pct="([\d.]+)"/g;
const rows=[];let m;
while((m=rowRe.exec(html))) rows.push({kind:m[1],dataset:{path:m[2],stmts:m[3],missed:m[4],pct:m[5]}});
// --- minimal DOM ---
function mkRow(r){
  const caret={textContent:''};
  return {kind:r.kind,dataset:r.dataset,style:{},
    classList:{contains:c=>c===r.kind},
    querySelector:s=>s==='.caret'?caret:null,
    _caret:caret};
}
const trs=rows.map(mkRow);
const tb={rows:trs,_order:[],handlers:{},
  appendChild(n){const i=this._order.indexOf(n);if(i>=0)this._order.splice(i,1);this._order.push(n);},
  addEventListener(e,f){this.handlers[e]=f;}};
const ths=[['path','package / file'],['stmts','statements'],['missed','uncovered'],['pct','%']]
  .map(([k,l])=>({dataset:{key:k,label:l},textContent:l,handlers:{},addEventListener(e,f){this.handlers[e]=f;}}));
const inputs={filter:{handlers:{},addEventListener(e,f){this.handlers[e]=f;}},
              'toggle-all':{handlers:{},addEventListener(e,f){this.handlers[e]=f;}}};
global.document={
  querySelector:s=>s==='#cov tbody'?tb:null,
  querySelectorAll:s=>s==='#cov th[data-key]'?ths:[],
  getElementById:id=>inputs[id]};
// --- run the report script ---
const js=html.match(/<script>([\s\S]*?)<\/script>/)[1];
try{ eval(js); }catch(e){ console.log('SCRIPT FAILED on load:',e.message); process.exit(1); }

const visiblePkgs=()=>trs.filter(r=>r.kind==='pkg'&&r.style.display!=='none').map(r=>r.dataset.path);
const visibleFiles=()=>trs.filter(r=>r.kind==='file'&&r.style.display!=='none').length;
const asNums=k=>tb._order.filter(r=>r.kind==='pkg').map(r=>parseFloat(r.dataset[k]));
const sorted=(a,d)=>a.every((v,i)=>i===0||(d>0?a[i-1]<=v:a[i-1]>=v));

let ok=true;const chk=(name,cond)=>{console.log((cond?'✓':'✗')+' '+name);if(!cond)ok=false;};
chk('start: files collapsed', visibleFiles()===0);
chk('start: packages visible', visiblePkgs().length===rows.filter(r=>r.kind==='pkg').length);

try{ ths[1].handlers.click(); }catch(e){ console.log('SCRIPT FAILED on header click:',e.message); process.exit(1); }
chk('click "statements" → ascending sort', sorted(asNums('stmts'),1));
chk('header got the ↑ arrow', ths[1].textContent.includes('↑'));
ths[1].handlers.click();
chk('second click → descending', sorted(asNums('stmts'),-1));
chk('arrow changed to ↓', ths[1].textContent.includes('↓'));
ths[3].handlers.click();
chk('click "%" → sort by percentage', sorted(asNums('pct'),1)||sorted(asNums('pct'),-1));
chk('previous column lost its arrow', ths[1].textContent==='statements');

inputs['toggle-all'].handlers.click();
chk('expand all → files visible', visibleFiles()===rows.filter(r=>r.kind==='file').length);
inputs['toggle-all'].handlers.click();
chk('collapse all → no files visible', visibleFiles()===0);

const needle=rows.find(r=>r.kind==='file').dataset.path.split('/').pop();
inputs.filter.handlers.input({target:{value:needle}});
chk('filter shows and expands matches', visibleFiles()>0&&visiblePkgs().length>0);
inputs.filter.handlers.input({target:{value:'surely-nothing-matches'}});
chk('filter without matches hides everything', visiblePkgs().length===0&&visibleFiles()===0);
inputs.filter.handlers.input({target:{value:''}});
chk('clearing the filter restores packages', visiblePkgs().length===rows.filter(r=>r.kind==='pkg').length);
process.exit(ok?0:1);
