package adapters

// Wire contracts checked against official upstream code (not production data):
// metatube-community/metatube-sdk-go fdadc9c: model/movie.go,
// route/search.go, route/route.go, errors/errors.go.
// Fixtures are synthetic examples of these DTOs; they are not live-service tests.
// R18.dev is queried directly. MetaTube can query one provider or all providers;
// each result carries its provider so field-level provenance stays explicit.
// MetaTube's generic 404 envelope is shared by route and search failure: callers
// must treat that ambiguous response as a protocol/configuration review, never
// silently conclude that a user's movie does not exist.
