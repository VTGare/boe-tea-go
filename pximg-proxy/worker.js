import guide from "./index.html";

const IMAGE_PATH = /^\/(img-original|img-master|c|custom-thumb|user-profile|img-zip-ugoira)\//;
const BAD_PATH = /(?:%2e|%2f|%5c|%00|%252e|%252f|\\|\/\.\.(?:\/|$)|^\.\.(?:\/|$))/i;
const YEAR = 365 * 24 * 60 * 60;

const ALLOWED_CONTENT_TYPES = new Set([
	"image/jpeg",
	"image/png",
	"image/gif",
	"image/webp",
	"application/zip",
]);

const PASSTHROUGH_HEADERS = [
	"content-type",
	"content-length",
	"content-range",
	"accept-ranges",
	"etag",
	"last-modified",
];

const GUIDE_HEADERS = {
	"content-type": "text/html; charset=utf-8",
	"cache-control": "public, max-age=3600",
	"content-security-policy":
		"default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
	"referrer-policy": "no-referrer",
	"x-content-type-options": "nosniff",
};

const ERROR_HEADERS = {
	"content-type": "text/plain; charset=utf-8",
	"cache-control": "no-store",
	"x-content-type-options": "nosniff",
	"referrer-policy": "no-referrer",
};

function errorResponse(status, body, extraHeaders) {
	return new Response(body, {
		status,
		headers: extraHeaders ? { ...ERROR_HEADERS, ...extraHeaders } : ERROR_HEADERS,
	});
}

function rawPathname(rawURL) {
	const schemeEnd = rawURL.indexOf("://");
	if (schemeEnd === -1) {
		return rawURL;
	}

	const afterHost = rawURL.slice(schemeEnd + 3);
	const cut = afterHost.search(/[/?#\\]/);
	if (cut === -1 || afterHost[cut] === "?" || afterHost[cut] === "#") {
		return "";
	}

	const rest = afterHost.slice(cut);
	const queryOrHash = rest.search(/[?#]/);
	return queryOrHash === -1 ? rest : rest.slice(0, queryOrHash);
}

export default {
	async fetch(request) {
		if (request.method !== "GET" && request.method !== "HEAD") {
			return errorResponse(405, "Method Not Allowed", { allow: "GET, HEAD" });
		}

		if (BAD_PATH.test(rawPathname(request.url))) {
			return errorResponse(400, "Bad Request");
		}

		const url = new URL(request.url);

		if (url.pathname === "/") {
			return new Response(request.method === "HEAD" ? null : guide, { headers: GUIDE_HEADERS });
		}

		if (url.pathname === "/robots.txt") {
			return new Response(
				request.method === "HEAD" ? null : "User-agent: *\nAllow: /$\nDisallow: /\n",
				{ headers: { "content-type": "text/plain" } },
			);
		}

		if (!IMAGE_PATH.test(url.pathname)) {
			return errorResponse(404, "Not found");
		}

		const headers = { Referer: "https://www.pixiv.net/" };
		const range = request.headers.get("range");
		if (range) {
			headers.Range = range;
		}

		const cf = {
			cacheTtlByStatus: {
				200: YEAR,
				206: -1,
				"300-399": -1,
				"400-403": -1,
				404: 60,
				"405-499": -1,
				"500-599": -1,
			},
		};
		if (!range) {
			cf.cacheEverything = true;
		}

		// i.pximg.net serves every image, R18 included, to any request with this Referer.
		// Image paths never change content, so 200 responses are cached for a year.
		let upstream;
		try {
			upstream = await fetch(`https://i.pximg.net${url.pathname}`, {
				method: request.method,
				headers,
				redirect: "manual",
				cf,
			});
		} catch {
			return errorResponse(502, "Bad Gateway");
		}

		if (upstream.status >= 300 && upstream.status < 400) {
			upstream.body?.cancel().catch(() => {});
			return errorResponse(502, "Bad Gateway");
		}

		if (upstream.status !== 200 && upstream.status !== 206) {
			upstream.body?.cancel().catch(() => {});

			if (upstream.status === 404) {
				return errorResponse(404, "Not found");
			}

			if (upstream.status === 403) {
				return errorResponse(403, "Forbidden");
			}

			return errorResponse(502, "Bad Gateway");
		}

		const rawType = upstream.headers.get("content-type") ?? "";
		const mediaType = rawType.split(";", 1)[0].trim().toLowerCase();
		if (!ALLOWED_CONTENT_TYPES.has(mediaType)) {
			upstream.body?.cancel().catch(() => {});
			return errorResponse(502, "Bad Gateway");
		}

		const responseHeaders = new Headers({
			"x-content-type-options": "nosniff",
			"content-security-policy": "default-src 'none'; sandbox",
			"referrer-policy": "no-referrer",
			"cache-control":
				upstream.status === 200
					? `public, max-age=${YEAR}, immutable`
					: "no-store",
		});

		for (const name of PASSTHROUGH_HEADERS) {
			const value = upstream.headers.get(name);
			if (value !== null) {
				responseHeaders.set(name, value);
			}
		}

		if (request.method === "HEAD") {
			upstream.body?.cancel().catch(() => {});
			return new Response(null, {
				status: upstream.status,
				headers: responseHeaders,
			});
		}

		return new Response(upstream.body, {
			status: upstream.status,
			headers: responseHeaders,
		});
	},
};
