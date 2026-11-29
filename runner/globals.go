package runner

import (
	"net/url"
	"strings"

	"github.com/dop251/goja"
)

// noLocale makes the calls that write a date or a number for a locale
// refuse a locale and options, which the engine would ignore or misread: a
// script has no Intl. With neither, each writes as it did.
const noLocale = `(function () {
	function plain(proto, name, write) {
		Object.defineProperty(proto, name, { writable: true, configurable: true, value: function (locales, options) {
			if (locales !== undefined || options !== undefined) {
				throw new TypeError(name + " takes no locale and no options, since a script has no Intl: " +
					"time.clock gives a date and a time of day in a zone")
			}
			return write.call(this)
		} })
	}
	for (const name of ["toLocaleString", "toLocaleDateString", "toLocaleTimeString"]) {
		plain(Date.prototype, name, Date.prototype[name])
	}
	plain(Number.prototype, "toLocaleString", Number.prototype.toString)
})()`

// urlClass makes URL, the language's own way to read a URL and to resolve
// one against another. Its fields are read only.
const urlClass = `(function (parts) {
	class URLSearchParams {
		#pairs
		constructor(pairs) { this.#pairs = pairs }
		get size() { return this.#pairs.length }
		get(name) { const found = this.#pairs.find((p) => p[0] === String(name)); return found ? found[1] : null }
		getAll(name) { return this.#pairs.filter((p) => p[0] === String(name)).map((p) => p[1]) }
		has(name) { return this.#pairs.some((p) => p[0] === String(name)) }
		keys() { return this.#pairs.map((p) => p[0]).values() }
		values() { return this.#pairs.map((p) => p[1]).values() }
		entries() { return this.#pairs.map((p) => [p[0], p[1]]).values() }
		forEach(each) { for (const [name, value] of this.entries()) each(value, name, this) }
		[Symbol.iterator]() { return this.entries() }
		toString() { return this.#pairs.map((p) => encodeURIComponent(p[0]) + "=" + encodeURIComponent(p[1])).join("&") }
	}
	class URL {
		constructor(url, base) {
			const read = parts(String(url), base === undefined ? undefined : String(base))
			if (!read) throw new TypeError("Invalid URL: " + url)
			Object.assign(this, read, { searchParams: Object.freeze(new URLSearchParams(read.searchParams)) })
			Object.freeze(this)
		}
		static canParse(url, base) { return !!parts(String(url), base === undefined ? undefined : String(base)) }
		toString() { return this.href }
		toJSON() { return this.href }
	}
	Object.defineProperty(globalThis, "URL", { value: URL, writable: true, configurable: true })
})`

// urlParts reads a URL, resolved against a base when one is given, and
// gives the fields a URL has, or nothing for text that is not a URL.
func urlParts(vm *goja.Runtime) func(goja.FunctionCall) goja.Value {
	return func(call goja.FunctionCall) goja.Value {
		u, err := url.Parse(strings.TrimSpace(call.Argument(0).String()))
		if err == nil && !goja.IsUndefined(call.Argument(1)) {
			var base *url.URL
			if base, err = url.Parse(strings.TrimSpace(call.Argument(1).String())); err == nil && base.Scheme != "" {
				u = base.ResolveReference(u)
			}
		}
		if err != nil || u.Scheme == "" {
			return goja.Null()
		}
		u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
		if port := u.Port(); port != "" && port == map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}[u.Scheme] {
			u.Host = u.Hostname()
			if strings.Contains(u.Host, ":") {
				u.Host = "[" + u.Host + "]"
			}
		}
		if u.Host != "" && u.Path == "" {
			u.Path = "/"
		}
		pairs := [][]string{}
		for _, pair := range strings.Split(u.RawQuery, "&") {
			name, value, _ := strings.Cut(pair, "=")
			if pair != "" {
				pairs = append(pairs, []string{queryText(name), queryText(value)})
			}
		}
		search, hash, origin := "", "", "null"
		if u.RawQuery != "" {
			search = "?" + u.RawQuery
		}
		if u.EscapedFragment() != "" {
			hash = "#" + u.EscapedFragment()
		}
		if u.Host != "" {
			origin = u.Scheme + "://" + u.Host
		}
		password, _ := u.User.Password()
		hostname := u.Hostname()
		if strings.Contains(hostname, ":") {
			hostname = "[" + hostname + "]"
		}
		pathname := u.EscapedPath()
		if u.Opaque != "" {
			pathname = u.Opaque
		}
		return vm.ToValue(map[string]any{
			"href": u.String(), "origin": origin, "protocol": u.Scheme + ":", "username": u.User.Username(), "password": password,
			"host": u.Host, "hostname": hostname, "port": u.Port(), "pathname": pathname, "search": search, "hash": hash,
			"searchParams": pairs,
		})
	}
}

// queryText reads a name or a value of a query. One with a percent escape
// that cannot be read is kept as written, with + as a space.
func queryText(part string) string {
	if text, err := url.QueryUnescape(part); err == nil {
		return text
	}
	return strings.ReplaceAll(part, "+", " ")
}

// setGlobals gives a script's engine what Corbie adds to the language's
// own objects.
func setGlobals(vm *goja.Runtime) {
	if _, err := vm.RunString(noLocale); err != nil {
		panic(err)
	}
	class, err := vm.RunString(urlClass)
	if err != nil {
		panic(err)
	}
	make, _ := goja.AssertFunction(class)
	if _, err := make(goja.Undefined(), vm.ToValue(urlParts(vm))); err != nil {
		panic(err)
	}
}
