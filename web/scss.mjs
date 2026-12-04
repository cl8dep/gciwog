import * as sass from 'sass';

// compileScss compiles src/app.scss against GitLab CE stylesheets found in ceStyles.
export const compileScss = (ceStyles) =>
  sass.compile('src/app.scss', {
    // pnpm keeps the dependencies of @gitlab/ui, such as pikaday, under .pnpm/node_modules.
    loadPaths: ['node_modules', 'node_modules/.pnpm/node_modules', ceStyles],
    quietDeps: true,
    silenceDeprecations: ['import', 'global-builtin', 'color-functions'],
    logger: sass.Logger.silent,
  });
