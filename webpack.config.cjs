const path = require('node:path');
const CopyWebpackPlugin = require('copy-webpack-plugin');

module.exports = {
  entry: './src/module.tsx',
  output: {
    path: path.resolve(__dirname, 'dist'),
    filename: 'module.js',
    library: { type: 'system' },
    clean: false,
  },
  resolve: { extensions: ['.tsx', '.ts', '.js'] },
  externals: ['react', '@grafana/data', '@grafana/runtime', '@grafana/ui', '@emotion/css'],
  externalsType: 'system',
  module: {
    rules: [{ test: /\.tsx?$/, loader: 'ts-loader', exclude: /node_modules/ }],
  },
  plugins: [
    new CopyWebpackPlugin({ patterns: [{ from: 'src/plugin.json' }, { from: 'src/img', to: 'img' }] }),
  ],
  performance: { hints: false },
};
