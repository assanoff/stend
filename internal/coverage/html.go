package coverage

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const styleCSS = `
:root{--bg:#fff;--fg:#1c1e21;--muted:#6b7280;--line:#e5e7eb;--hit:#d8f3dc;--hit-b:#2d6a4f;
--miss:#ffd9d9;--miss-b:#b91c1c;--part:#fff3bf;--part-b:#b45309;--accent:#1f6feb;--zebra:#f4f6f8}
@media (prefers-color-scheme:dark){:root{--bg:#0d1117;--fg:#e6edf3;--muted:#8b949e;--line:#30363d;
--hit:#0f2f1d;--hit-b:#3fb950;--miss:#3a1416;--miss-b:#f85149;--part:#3a2f0b;--part-b:#d29922;
--accent:#58a6ff;--zebra:#161b22}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);
font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif}
header{padding:20px 24px;border-bottom:1px solid var(--line);display:flex;flex-wrap:wrap;
gap:16px;align-items:baseline}
h1{font-size:18px;margin:0;font-weight:600}
a{color:var(--accent);text-decoration:none}a:hover{text-decoration:underline}
.total{font-size:26px;font-weight:700}
.muted{color:var(--muted)}
main{padding:16px 24px 48px}
.toolbar{display:flex;gap:10px;align-items:center;margin:0 0 12px}
input[type=search]{padding:6px 10px;border:1px solid var(--line);border-radius:6px;
background:var(--bg);color:var(--fg);min-width:280px}
button{padding:6px 12px;border:1px solid var(--line);border-radius:6px;background:var(--bg);
color:var(--fg);cursor:pointer;font:inherit}
button:hover{border-color:var(--accent);color:var(--accent)}
table{border-collapse:collapse;width:100%;font-size:13px;table-layout:fixed}
th,td{padding:6px 10px;border-bottom:1px solid var(--line);white-space:nowrap;
overflow:hidden;text-overflow:ellipsis}
th{position:sticky;top:0;background:var(--bg);cursor:pointer;user-select:none;
font-weight:600;text-align:left;border-bottom:2px solid var(--line);text-overflow:clip}
th.no-sort{cursor:default}
/* Numeric columns: the header is aligned the same way as the cell values. */
th.num,td.num{text-align:right;font-variant-numeric:tabular-nums}
col.c-name{width:auto}col.c-num{width:132px}col.c-pct{width:96px}col.c-bar{width:160px}
tr.pkg{background:var(--zebra);cursor:pointer}
tr.pkg td{font-weight:600;border-top:1px solid var(--line)}
tr.file td.name{padding-left:32px;font-weight:400}
.caret{display:inline-block;width:14px;color:var(--muted)}
.count{color:var(--muted);font-weight:400;font-size:12px;margin-left:8px}
.bar{position:relative;display:block;height:10px;width:100%;max-width:140px;
background:var(--miss);border-radius:5px;overflow:hidden}
.bar>i{position:absolute;inset:0 auto 0 0;background:var(--hit-b);display:block}
.legend{display:flex;gap:14px;align-items:center;font-size:12px;color:var(--muted);margin:10px 0 0}
.swatch{display:inline-block;width:12px;height:12px;border-radius:3px;vertical-align:-2px;margin-right:4px}
pre.src{margin:0;font:12px/1.55 ui-monospace,SFMono-Regular,Menlo,monospace;overflow-x:auto}
.src table{border-collapse:collapse;width:auto;min-width:100%;table-layout:auto}
.src td{border:0;padding:0 8px;white-space:pre;overflow:visible}
.src tbody tr{background:transparent}
.ln{color:var(--muted);text-align:right;user-select:none;width:1%;
border-right:1px solid var(--line)!important;position:sticky;left:0;background:var(--bg)}
.hits{color:var(--muted);text-align:right;width:1%;font-size:11px}
tr.cov td.code{background:var(--hit);border-left:3px solid var(--hit-b)}
tr.mis td.code{background:var(--miss);border-left:3px solid var(--miss-b)}
tr.par td.code{background:var(--part);border-left:3px solid var(--part-b)}
tr.neu td.code{border-left:3px solid transparent}
`

// treeJS drives a single "package → its files" table: sorting reorders
// packages and the files within each package without breaking the grouping,
// and the path filter shows a package if it or any of its files matches.
const treeJS = `
(function(){
var tb=document.querySelector('#cov tbody');
var groups=[],cur=null;
[].slice.call(tb.rows).forEach(function(r){
  if(r.classList.contains('pkg')){cur={pkg:r,files:[],open:false};groups.push(cur);}
  else if(cur){cur.files.push(r);}
});
var key='pct',dir=1,q='';

function num(v){var n=parseFloat(v);return isNaN(n)?null:n;}
function cmp(a,b){
  var x=a.dataset[key],y=b.dataset[key],nx=num(x),ny=num(y);
  if(nx!==null&&ny!==null)return (nx-ny)*dir;
  return String(x).localeCompare(String(y))*dir;
}
// groups are {pkg,files,open} objects, not table rows: compare the package
// header row, otherwise a.dataset is undefined and sorting breaks.
function cmpGroup(a,b){return cmp(a.pkg,b.pkg);}
function caret(g,open){
  g.pkg.querySelector('.caret').textContent=g.files.length?(open?'▾':'▸'):' ';
}
function render(){
  groups.sort(cmpGroup);
  groups.forEach(function(g){
    g.files.sort(cmp);
    tb.appendChild(g.pkg);
    g.files.forEach(function(f){tb.appendChild(f);});
  });
  apply();
}
function apply(){
  groups.forEach(function(g){
    var pkgHit=g.pkg.dataset.path.toLowerCase().indexOf(q)>=0;
    var any=pkgHit;
    // With an active filter, matches are always expanded; otherwise a matching
    // file would stay hidden inside a collapsed package.
    var open=q?true:g.open;
    g.files.forEach(function(f){
      var hit=pkgHit||f.dataset.path.toLowerCase().indexOf(q)>=0;
      if(hit)any=true;
      f.style.display=(hit&&open)?'':'none';
    });
    g.pkg.style.display=any?'':'none';
    caret(g,open&&any);
  });
}
tb.addEventListener('click',function(e){
  var row=e.target.closest('tr.pkg');
  if(!row||e.target.closest('a'))return;
  var g=groups.filter(function(x){return x.pkg===row;})[0];
  if(!g)return;
  g.open=!g.open;apply();
});
document.querySelectorAll('#cov th[data-key]').forEach(function(th){
  th.addEventListener('click',function(){
    if(key===th.dataset.key)dir=-dir;else{key=th.dataset.key;dir=1;}
    document.querySelectorAll('#cov th[data-key]').forEach(function(o){
      o.textContent=o.dataset.label;});
    th.textContent=th.dataset.label+(dir===1?' ↑':' ↓');
    render();
  });
});
document.getElementById('filter').addEventListener('input',function(e){
  q=e.target.value.toLowerCase().trim();apply();
});
document.getElementById('toggle-all').addEventListener('click',function(){
  var open=groups.some(function(g){return !g.open;});
  groups.forEach(function(g){g.open=open;});apply();
});
apply();
})();
`

func bar(p float64) string {
	return fmt.Sprintf(`<span class="bar"><i style="width:%.1f%%"></i></span>`, p)
}

func pctOf(covered, stmts int) float64 {
	if stmts == 0 {
		return 0
	}
	return float64(covered) * 100 / float64(stmts)
}

// pkgAgg is a package row: the totals of its files.
type pkgAgg struct {
	path           string
	stmts, covered int
	files          []*fileCov
}

// writeIndex renders a single table: a package row with its files below it.
// Percentages are computed on both levels. The default sort is by coverage,
// ascending, so the least covered code is at the top.
func writeIndex(o Options, files []*fileCov, sum Summary) error {
	byPkg := map[string]*pkgAgg{}
	for _, f := range files {
		dir := filepath.ToSlash(filepath.Dir(f.relPath))
		if dir == "." {
			dir = "(module root)"
		}
		p := byPkg[dir]
		if p == nil {
			p = &pkgAgg{path: dir}
			byPkg[dir] = p
		}
		p.stmts += f.stmts
		p.covered += f.covered
		p.files = append(p.files, f)
	}
	pkgs := make([]*pkgAgg, 0, len(byPkg))
	for _, p := range byPkg {
		pkgs = append(pkgs, p)
	}
	sort.Slice(pkgs, func(i, j int) bool {
		a, b := pctOf(pkgs[i].covered, pkgs[i].stmts), pctOf(pkgs[j].covered, pkgs[j].stmts)
		if a == b {
			return pkgs[i].path < pkgs[j].path
		}
		return a < b
	})

	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Coverage — %s</title><style>%s</style></head><body>`, esc(o.Title), styleCSS)

	fmt.Fprintf(&b, `<header><h1>E2E test coverage — %s</h1>
<span class="total">%.1f%%</span>
<span class="muted">%d of %d statements · %d files · %d packages</span>
<span class="muted"><a href="coverage-go.html">standard go tool cover report</a> ·
<a href="coverage.out">coverage.out</a></span></header><main>`,
		esc(o.Title), sum.Percent(), sum.Covered, sum.Statements, sum.Files, len(pkgs))

	b.WriteString(`<div class="toolbar">
<input id="filter" type="search" placeholder="filter by path (package or file)…">
<button id="toggle-all" type="button">expand / collapse all</button>
</div>
<table id="cov">
<colgroup><col class="c-name"><col class="c-num"><col class="c-num"><col class="c-pct"><col class="c-bar"></colgroup>
<thead><tr>
<th data-key="path" data-label="package / file">package / file</th>
<th data-key="stmts"  data-label="statements" class="num">statements</th>
<th data-key="missed" data-label="uncovered"  class="num">uncovered</th>
<th data-key="pct"    data-label="%"          class="num">% &uarr;</th>
<th class="no-sort"></th></tr></thead><tbody>`)

	for _, p := range pkgs {
		pp := pctOf(p.covered, p.stmts)
		fmt.Fprintf(&b, `<tr class="pkg" data-path="%s" data-stmts="%d" data-missed="%d" data-pct="%.4f">
<td class="name"><span class="caret">&#9656;</span>%s<span class="count">%d file(s)</span></td>
<td class="num">%d</td><td class="num">%d</td><td class="num">%.1f</td><td>%s</td></tr>`,
			esc(p.path), p.stmts, p.stmts-p.covered, pp,
			esc(p.path), len(p.files), p.stmts, p.stmts-p.covered, pp, bar(pp))

		fs := append([]*fileCov(nil), p.files...)
		sort.Slice(fs, func(i, j int) bool {
			if fs[i].percent() == fs[j].percent() {
				return fs[i].relPath < fs[j].relPath
			}
			return fs[i].percent() < fs[j].percent()
		})
		for _, f := range fs {
			fmt.Fprintf(&b, `<tr class="file" data-path="%s" data-stmts="%d" data-missed="%d" data-pct="%.4f">
<td class="name"><a href="files/%s" title="%s">%s</a></td>
<td class="num">%d</td><td class="num">%d</td><td class="num">%.1f</td><td>%s</td></tr>`,
				esc(f.relPath), f.stmts, f.stmts-f.covered, f.percent(),
				esc(f.outName), esc(f.relPath), esc(filepath.Base(f.relPath)),
				f.stmts, f.stmts-f.covered, f.percent(), bar(f.percent()))
		}
	}
	fmt.Fprintf(&b, `</tbody></table></main><script>%s</script></body></html>`, treeJS)

	return os.WriteFile(sum.IndexPath, []byte(b.String()), 0o644)
}

// writeFilePage renders the source with line highlighting.
func writeFilePage(o Options, f *fileCov) error {
	src, err := os.ReadFile(filepath.Join(o.SrcDir, filepath.FromSlash(f.relPath)))
	if err != nil {
		return fmt.Errorf("coverage: cannot read %s: %w", f.relPath, err)
	}
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	states, counts := lineStates(f, len(lines))

	var b strings.Builder
	fmt.Fprintf(&b, `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s — coverage</title><style>%s</style></head><body>`, esc(f.relPath), styleCSS)
	fmt.Fprintf(&b, `<header><h1><a href="../index.html">← all files</a> &nbsp; %s</h1>
<span class="total">%.1f%%</span>
<span class="muted">%d of %d statements</span></header>
<main><p class="legend">
<span><span class="swatch" style="background:var(--hit)"></span>executed</span>
<span><span class="swatch" style="background:var(--part)"></span>partial (line has both executed and unexecuted blocks)</span>
<span><span class="swatch" style="background:var(--miss)"></span>never executed</span>
<span>no fill — non-executable lines</span></p>
<div class="src"><table><tbody>`,
		esc(f.relPath), f.percent(), f.covered, f.stmts)

	cls := map[lineState]string{lineNeutral: "neu", lineCovered: "cov", linePartial: "par", lineUncovered: "mis"}
	for i, text := range lines {
		n := i + 1
		if n == len(lines) && text == "" {
			break
		}
		hits := ""
		if states[n] == lineCovered || states[n] == linePartial {
			hits = fmt.Sprintf("%d×", counts[n])
		}
		fmt.Fprintf(&b, `<tr class="%s" id="L%d"><td class="ln"><a href="#L%d">%d</a></td>`+
			`<td class="hits">%s</td><td class="code">%s</td></tr>`,
			cls[states[n]], n, n, n, hits, esc(text))
	}
	b.WriteString(`</tbody></table></div></main></body></html>`)

	return os.WriteFile(filepath.Join(o.OutDir, "files", f.outName), []byte(b.String()), 0o644)
}
