module.exports = {
  apiClient: {
    async get() {
      throw new Error('network access is not available in tests')
    },
    async post() {
      throw new Error('network access is not available in tests')
    },
  },
}
