// expect: LOAD ERROR E_PROVIDER_SOURCE at site/components.js:2: a component loads no provider.
steier.provider("./site").StaticSite("blog", {})
