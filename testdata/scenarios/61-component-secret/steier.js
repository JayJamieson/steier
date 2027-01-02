// expect: E_SECRET_LEAK at site/components.js:2: the secret the program passed reaches a prop that is not secretOk.
steier.provider("./site").StaticSite("blog", { token: steier.secret("api") })
