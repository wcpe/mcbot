const {nav} = require('./site.json')

module.exports = {
  docs: Object.entries(nav).map(([label, items]) => ({
    type: 'category',
    label,
    collapsed: false,
    items: items.map(([source, , title]) => ({
      type: 'doc',
      id: source.replace(/\.md$/, ''),
      label: title,
    })),
  })),
}
