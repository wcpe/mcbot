const {themes} = require('prism-react-renderer')
const site = require('./site.json')
const {sources, parseFrontMatter, sidebarItemsGenerator, repositoryLinks} = require('./src/documents')

const repo = 'https://github.com/wcpe/' + site.name
const peer = 'https://' + site.peer + '.wcpe.top/'

/** @type {import('@docusaurus/types').Config} */
module.exports = {
  title: site.name,
  tagline: site.kind,
  url: 'https://' + site.name + '.wcpe.top',
  baseUrl: '/',
  favicon: 'logo.svg',
  trailingSlash: false,
  i18n: {defaultLocale: 'zh-Hans', locales: ['zh-Hans']},
  onBrokenLinks: 'throw',
  onDuplicateRoutes: 'throw',
  onBrokenAnchors: 'throw',
  markdown: {
    format: 'md',
    parseFrontMatter,
    hooks: {onBrokenMarkdownLinks: 'throw'},
  },
  presets: [
    ['classic', {
      blog: false,
      pages: false,
      docs: {
        path: '..',
        include: sources,
        routeBasePath: '/',
        sidebarPath: './sidebars.js',
        sidebarItemsGenerator,
        sidebarCollapsed: false,
        editUrl: ({docPath}) => repo + '/edit/main/' + docPath,
        beforeDefaultRemarkPlugins: [repositoryLinks],
      },
      theme: {customCss: './src/custom.css'},
    }],
  ],
  themes: [
    ['@easyops-cn/docusaurus-search-local', {
      language: ['en', 'zh'],
      docsRouteBasePath: '/',
      indexBlog: false,
      highlightSearchTermsOnTargetPage: true,
    }],
  ],
  themeConfig: {
    colorMode: {respectPrefersColorScheme: true},
    navbar: {
      title: site.name,
      logo: {alt: '', src: 'logo.svg'},
      items: [
        {to: '/#' + site.jump, label: '快速上手', position: 'left'},
        {to: '/' + site.focus, label: site.action, position: 'left'},
        {href: peer, label: site.peer + ' 文档', position: 'right'},
        {href: repo, label: 'GitHub', position: 'right'},
      ],
    },
    docs: {sidebar: {hideable: true}},
    footer: {
      links: [
        {label: '全部文档', to: '/contents'},
        {label: '变更记录', to: '/changelog'},
        {label: '下载', href: repo + '/releases'},
        {label: '反馈文档问题', href: repo + '/issues/new/choose'},
        {label: 'MIT License', href: repo + '/blob/main/LICENSE'},
      ],
    },
    prism: {
      theme: themes.github,
      darkTheme: themes.dracula,
      additionalLanguages: ['go', 'bash', 'powershell', 'ini'],
    },
  },
}
