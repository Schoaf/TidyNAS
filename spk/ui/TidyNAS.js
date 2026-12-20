// Opens TidyNAS in a window on the DSM desktop. DSM loads this file, so it uses the framework of DSM.
Ext.namespace("SYNO.SDS.TidyNAS");

Ext.define("SYNO.SDS.TidyNAS.Application", {
  extend: "SYNO.SDS.AppInstance",
  appWindowName: "SYNO.SDS.TidyNAS.MainWindow",
  constructor: function () {
    this.callParent(arguments);
  }
});

Ext.define("SYNO.SDS.TidyNAS.MainWindow", {
  extend: "SYNO.SDS.AppWindow",
  constructor: function (config) {
    this.appInstance = config.appInstance;
    var folder = (this.jsConfig && this.jsConfig.jsBaseURL) || "webman/3rdparty/TidyNAS";
    SYNO.SDS.TidyNAS.MainWindow.superclass.constructor.call(this, Ext.apply({
      layout: "fit",
      cls: "syno-app-win",
      resizable: true,
      maximizable: true,
      minimizable: true,
      width: 1100,
      height: 720,
      // The time keeps the browser from showing the page of an older version.
      html: '<iframe src="' + folder + "/index.html?v=" + Date.now() +
        '" title="TidyNAS" style="display:block;width:100%;height:100%;border:0"></iframe>'
    }, config));
  },
  onClose: function () {
    SYNO.SDS.TidyNAS.MainWindow.superclass.onClose.apply(this, arguments);
    this.doClose();
    return true;
  }
});
