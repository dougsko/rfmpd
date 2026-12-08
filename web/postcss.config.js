module.exports = {
  plugins: {
    // Import CSS files using @import
    'postcss-import': {
      path: ['static/css'],
      skipDuplicates: true,
    },

    // Enable nested CSS syntax (like Sass)
    'postcss-nested': {
      preserveEmpty: true,
    },

    // Custom media queries (@custom-media)
    'postcss-custom-media': {
      preserve: false,
    },

    // Custom properties (CSS variables) - preserve for modern browsers
    // We target modern Chrome, so no fallback needed
    // 'postcss-custom-properties': {},

    // Autoprefixer for vendor prefixes
    'autoprefixer': {
      flexbox: true,
      grid: 'autoplace',
      // Target modern Chrome only
      overrideBrowserslist: [
        'last 2 Chrome versions',
        'last 2 Firefox versions',
        'last 2 Safari versions',
        'last 2 Edge versions',
      ],
    },

    // Minify CSS for production
    ...(process.env.NODE_ENV === 'production' ? {
      'cssnano': {
        preset: 'default',
        discardComments: {
          removeAll: true,
        },
        normalizeWhitespace: true,
        minifyFontValues: true,
        minifyGradients: true,
        minifyParams: true,
        minifySelectors: true,
      },
    } : {}),
  },
};