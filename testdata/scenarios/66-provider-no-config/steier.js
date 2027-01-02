// expect: E_PROVIDER_NO_CONFIG at line 4: web offers only components, so config is refused, even {}.
const fake = steier.provider("./fake")
steier.provider("./web").StaticSite("ok", { fake })
steier.provider("./web", {}).StaticSite("blog", { fake })
