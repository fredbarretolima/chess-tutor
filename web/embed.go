// Package web embute o frontend estático no binário Go.
//
// Com //go:embed não precisamos de Node.js, bundler ou de copiar arquivos no
// Dockerfile: o binário final já contém HTML, CSS e JavaScript.
package web

import "embed"

// Static contém web/static no momento da compilação.
// O prefixo "all:" inclui também arquivos começando com "_" ou ".".
//
//go:embed all:static
var Static embed.FS
