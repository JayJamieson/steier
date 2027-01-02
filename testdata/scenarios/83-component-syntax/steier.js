// expect: LOAD ERROR E_SYNTAX at site/components.js:2, the line of a provider's components that does not parse.
steier.provider("./site").StaticSite("blog", {})
