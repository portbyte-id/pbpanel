// Package httpapi holds the router, the middleware chain, the handlers and the embedded SPA.
//
// Everything the package needs is passed in through Deps, and the router, the
// middleware and every handler are methods on one unexported server value, so a
// test can build a complete server over a temp database without touching a global.
package httpapi
