module.exports = {
  presets: [require('@gitlab/ui/tailwind.defaults')],
  content: ['../internal/ui/templates/*.html', '../internal/ui/*.go', '../internal/ui/static/app.js'],
};
