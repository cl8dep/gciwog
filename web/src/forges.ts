export interface ForgeMeta { label: string; logo: string }

export const forgeMeta: Record<string, ForgeMeta> = {
  forgejo:   { label: 'Forgejo',        logo: 'https://forgejo.org/favicon.ico' },
  github:    { label: 'GitHub',          logo: 'https://github.githubassets.com/favicons/favicon.svg' },
  gitea:     { label: 'Gitea',           logo: 'https://gitea.com/favicon.ico' },
  gogs:      { label: 'Gogs',            logo: 'https://gogs.io/favicon.ico' },
  bitbucket: { label: 'Bitbucket Cloud', logo: 'https://bitbucket.org/favicon.ico' },
};
