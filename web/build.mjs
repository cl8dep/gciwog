// Builds the UI assets from GitLab's own packages and the GitLab CE stylesheets in gitlab-ce/
// into public/vendor, which Vite copies into dist.
import { cpSync, mkdirSync, writeFileSync } from 'node:fs';
import { compileScss } from './scss.mjs';
import postcss from 'postcss';
import tailwind from 'tailwindcss';

const out = 'public/vendor';
mkdirSync(out, { recursive: true });

const scss = compileScss('gitlab-ce/stylesheets');
const input = `@tailwind base;\n@tailwind components;\n${scss.css}\n@tailwind utilities;\n`;
const css = await postcss([tailwind('./tailwind.config.cjs')]).process(input, { from: undefined });
writeFileSync(`${out}/app.css`, '/*! Built from GitLab CE stylesheets and @gitlab/ui, both MIT, Copyright (c) GitLab Inc. See web/README.md. */\n' + css.css);

cpSync('node_modules/@gitlab/svgs/dist/icons.svg', `${out}/icons.svg`);
// fonts.scss refers to the fonts relative to the stylesheet.
cpSync('node_modules/@gitlab/fonts/gitlab-sans', `${out}/gitlab-sans`, { recursive: true });
cpSync('node_modules/@gitlab/fonts/gitlab-mono', `${out}/gitlab-mono`, { recursive: true });
console.log(`app.css ${css.css.length} bytes`);
