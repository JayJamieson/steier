// expect: LOAD ERROR E_IMPORT at site/components.js:1: the import leaves the provider's folder.
steier.provider("./site").StaticSite("blog", {})
