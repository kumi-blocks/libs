window.addEventListener("load", function () {
  var root = document.getElementById("swagger-ui");
  var tryItOut = root.dataset.tryItOut === "true";
  window.ui = SwaggerUIBundle({
    url: new URL(root.dataset.specUrl, document.baseURI).href,
    dom_id: "#swagger-ui",
    deepLinking: true,
    validatorUrl: null,
    tryItOutEnabled: false,
    supportedSubmitMethods: tryItOut ? ["get", "put", "post", "delete", "options", "head", "patch", "trace"] : [],
    presets: [SwaggerUIBundle.presets.apis],
    layout: "BaseLayout"
  });
});
