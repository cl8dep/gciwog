// Copies the GitLab CE stylesheets that src/app.scss uses into gitlab-ce/.
// Usage: GITLAB_CE=/path/to/gitlab-org/gitlab node sync-ce.mjs
import { cpSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { dirname, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { compileScss } from './scss.mjs';

const ce = process.env.GITLAB_CE;
if (!ce) throw new Error('set GITLAB_CE to a gitlab-org/gitlab checkout');
const styles = `${ce}/app/assets/stylesheets`;

const files = compileScss(styles)
  .loadedUrls.map((u) => fileURLToPath(u))
  .filter((p) => p.startsWith(`${styles}/`));

rmSync('gitlab-ce', { recursive: true, force: true });
for (const f of files) {
  const to = `gitlab-ce/stylesheets/${relative(styles, f)}`;
  mkdirSync(dirname(to), { recursive: true });
  cpSync(f, to);
}
cpSync(`${ce}/LICENSE`, 'gitlab-ce/LICENSE');
const rev = execFileSync('git', ['-C', ce, 'rev-parse', 'HEAD']).toString().trim();
writeFileSync('gitlab-ce/REVISION', `${rev}\n`);
console.log(`copied ${files.length} stylesheets from gitlab-org/gitlab@${rev.slice(0, 8)}`);
